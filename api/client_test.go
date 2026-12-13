package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestTokenIsCachedUntilRefreshWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var fetches atomic.Int32
		c, f := newTestClient(func(*http.Request, string) *http.Response {
			n := fetches.Add(1)
			if n == 1 {
				return respond(http.StatusOK, `{"access_token":"t1","expires_in":"7200"}`)
			}
			return respond(http.StatusOK, fmt.Sprintf(`{"access_token":"t%d","expires_in":7200}`, n))
		})
		ctx := t.Context()
		for range 3 {
			if tok, err := c.Token(ctx); err != nil || tok != "t1" {
				t.Fatalf("Token = %q, %v, want t1", tok, err)
			}
		}
		time.Sleep(7200*time.Second - refreshBefore - time.Second)
		if tok, _ := c.Token(ctx); tok != "t1" {
			t.Fatalf("Token 61s before expiry = %q, want cached t1", tok)
		}
		time.Sleep(2 * time.Second)
		if tok, _ := c.Token(ctx); tok != "t1" {
			t.Fatalf("Token 59s before expiry = %q, want t1 while t2 is fetched in the background", tok)
		}
		synctest.Wait()
		if tok, _ := c.Token(ctx); tok != "t2" {
			t.Fatalf("Token after the background refresh = %q, want t2", tok)
		}
		if n := fetches.Load(); n != 2 {
			t.Fatalf("token fetched %d times, want 2", n)
		}
		if got := f.requests[0].body; got != `{"appId":"app","clientSecret":"secret"}` {
			t.Fatalf("token request body = %s", got)
		}
	})
}

func TestFailedRefreshKeepsTheTokenUntilItExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var fetches atomic.Int32
		c, f := newTestClient(func(r *http.Request, _ string) *http.Response {
			if r.URL.String() != testTokenURL {
				return respond(http.StatusOK, `{}`)
			}
			if fetches.Add(1) == 1 {
				return respond(http.StatusOK, `{"access_token":"t1","expires_in":120}`)
			}
			return respond(http.StatusServiceUnavailable, ``)
		})
		if _, err := c.Token(t.Context()); err != nil {
			t.Fatal(err)
		}
		do := func() {
			t.Helper()
			if err := c.Do(t.Context(), http.MethodGet, "/users/@me", nil, nil); err != nil {
				t.Fatalf("Do before the token expires = %v, want nil", err)
			}
		}
		fetched := func(want int32) {
			t.Helper()
			if n := fetches.Load(); n != want {
				t.Fatalf("token fetched %d times, want %d", n, want)
			}
		}
		// 进入刷新窗口后调用方不等待，两次调用共用一次后台刷新。
		time.Sleep(61 * time.Second)
		do()
		do()
		time.Sleep(2 * time.Second)
		fetched(1 + tokenFetchAttempts)
		// 刷新失败后 refreshRetryInterval 内不再刷新。
		do()
		time.Sleep(2 * time.Second)
		fetched(1 + tokenFetchAttempts)
		time.Sleep(refreshRetryInterval)
		do()
		time.Sleep(2 * time.Second)
		fetched(1 + 2*tokenFetchAttempts)
		for _, r := range f.apiRequests() {
			if r.auth != "QQBot t1" {
				t.Fatalf("API request %s sent with %q, want QQBot t1", r.url, r.auth)
			}
		}
		time.Sleep(time.Minute)
		want := Error{HTTPStatus: http.StatusServiceUnavailable, Message: "Service Unavailable"}
		err := c.Do(t.Context(), http.MethodGet, "/users/@me", nil, nil)
		if apiErr, ok := errors.AsType[*Error](err); !ok || *apiErr != want {
			t.Fatalf("Do after the token expired = %v, want %v", err, &want)
		}
	})
}

func TestConcurrentCallersShareOneTokenFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var fetches atomic.Int32
		release := make(chan struct{})
		c, _ := newTestClient(func(*http.Request, string) *http.Response {
			fetches.Add(1)
			<-release
			return respond(http.StatusOK, `{"access_token":"t1","expires_in":"7200"}`)
		})
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() {
				if tok, err := c.Token(t.Context()); err != nil || tok != "t1" {
					t.Errorf("Token = %q, %v, want t1", tok, err)
				}
			})
		}
		synctest.Wait()
		if n := fetches.Load(); n != 1 {
			t.Fatalf("%d token fetches in flight, want 1", n)
		}
		close(release)
		wg.Wait()
	})
}

func TestTokenReturnsWhenCallerCtxEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var fetches atomic.Int32
		c, _ := newTestClient(func(r *http.Request, _ string) *http.Response {
			fetches.Add(1)
			select {
			case <-time.After(5 * time.Second):
				return respond(http.StatusOK, `{"access_token":"t1","expires_in":"7200"}`)
			case <-r.Context().Done():
				return nil
			}
		})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start := time.Now()
		tok, err := c.Token(ctx)
		if elapsed := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || elapsed != time.Second {
			t.Fatalf("Token = %q, %v after %v, want context.DeadlineExceeded after 1s", tok, err, elapsed)
		}
		if tok, err := c.Token(t.Context()); err != nil || tok != "t1" {
			t.Fatalf("Token = %q, %v, want t1", tok, err)
		}
		if elapsed := time.Since(start); elapsed != 5*time.Second {
			t.Fatalf("second Token returned after %v, want 5s when the first fetch completes", elapsed)
		}
		if n := fetches.Load(); n != 1 {
			t.Fatalf("token fetched %d times, want 1", n)
		}
	})
}

// ctx 已结束且没有可用 token 时直接返回，不再起后台获取。
func TestTokenWithEndedCtxDoesNotFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var fetches atomic.Int32
		c, _ := newTestClient(func(*http.Request, string) *http.Response {
			fetches.Add(1)
			return respond(http.StatusOK, `{"access_token":"t1","expires_in":"7200"}`)
		})
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if tok, err := c.Token(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("Token = %q, %v, want context.Canceled", tok, err)
		}
		synctest.Wait()
		if n := fetches.Load(); n != 0 {
			t.Fatalf("token fetched %d times, want 0", n)
		}
	})
}

func TestTokenFetchTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := newTestClient(func(r *http.Request, _ string) *http.Response {
			<-r.Context().Done()
			return nil
		})
		start := time.Now()
		_, err := c.Token(t.Context())
		if elapsed := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || elapsed != tokenFetchTimeout {
			t.Fatalf("Token error = %v after %v, want context.DeadlineExceeded after %v", err, elapsed, tokenFetchTimeout)
		}
	})
}

func TestTokenResponseWithoutATokenIsNotRetried(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		wantErr *Error // 为 nil 时只要求返回错误
	}{
		{
			name:    "business error",
			body:    `{"code":100016,"message":"invalid appid or secret"}`,
			wantErr: &Error{HTTPStatus: http.StatusOK, Code: 100016, Message: "invalid appid or secret"},
		},
		{
			name:    "malformed body",
			body:    `<html>`,
			wantErr: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var fetches atomic.Int32
				c, _ := newTestClient(func(*http.Request, string) *http.Response {
					fetches.Add(1)
					return respond(http.StatusOK, tt.body)
				})
				_, err := c.Token(t.Context())
				apiErr, ok := errors.AsType[*Error](err)
				if err == nil || tt.wantErr != nil && (!ok || *apiErr != *tt.wantErr) {
					t.Fatalf("Token error = %#v, want %#v", err, tt.wantErr)
				}
				if n := fetches.Load(); n != 1 {
					t.Fatalf("token fetched %d times, want 1", n)
				}
			})
		})
	}
}

func TestConcurrent401sRefreshTokenOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var fetches, rejected atomic.Int32
		c, _ := newTestClient(func(r *http.Request, _ string) *http.Response {
			if r.URL.String() == testTokenURL {
				return respond(http.StatusOK, fmt.Sprintf(`{"access_token":"t%d","expires_in":"7200"}`, fetches.Add(1)))
			}
			if r.Header.Get("Authorization") == "QQBot t1" {
				time.Sleep(time.Duration(rejected.Add(1)) * time.Millisecond)
				return respond(http.StatusUnauthorized, `{"err_code":11244,"message":"token invalid"}`)
			}
			return respond(http.StatusOK, `{}`)
		})
		var wg sync.WaitGroup
		for range 50 {
			wg.Go(func() {
				if err := c.Do(t.Context(), http.MethodGet, "/users/@me", nil, nil); err != nil {
					t.Errorf("Do error = %v, want nil", err)
				}
			})
		}
		wg.Wait()
		if n := rejected.Load(); n != 50 {
			t.Fatalf("%d requests were rejected with t1, want all 50", n)
		}
		if n := fetches.Load(); n != 2 {
			t.Fatalf("token fetched %d times, want 2", n)
		}
	})
}

func TestDoRetriesA401Once(t *testing.T) {
	tests := []struct {
		name      string
		rejectAll bool // 为 true 时平台拒绝所有 token，为 false 时只拒绝第一个 token t1
		wantErr   error
	}{
		{"new token accepted", false, nil},
		{"new token rejected too", true, ErrUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var fetches atomic.Int32
			c, f := newTestClient(func(r *http.Request, _ string) *http.Response {
				if r.URL.String() == testTokenURL {
					return respond(http.StatusOK, fmt.Sprintf(`{"access_token":"t%d","expires_in":"7200"}`, fetches.Add(1)))
				}
				if tt.rejectAll || r.Header.Get("Authorization") == "QQBot t1" {
					return respond(http.StatusUnauthorized, `{"err_code":11244,"message":"token invalid"}`)
				}
				return respond(http.StatusOK, `{}`)
			})
			if err := c.Do(t.Context(), http.MethodPut, "/x", map[string]int{"code": 0}, nil); !errors.Is(err, tt.wantErr) {
				t.Fatalf("Do = %v, want %v", err, tt.wantErr)
			}
			want := []recorded{
				{http.MethodPut, testBaseURL + "/x", "QQBot t1", `{"code":0}`},
				{http.MethodPut, testBaseURL + "/x", "QQBot t2", `{"code":0}`},
			}
			if got := f.apiRequests(); !slices.Equal(got, want) || fetches.Load() != 2 {
				t.Fatalf("API requests = %+v after %d token fetches, want %+v after 2", got, fetches.Load(), want)
			}
		})
	}
}

func TestDoReturnsPlatformError(t *testing.T) {
	c, f := newTestClient(tokenOK(func(*http.Request, string) *http.Response {
		resp := respond(http.StatusTooManyRequests, `{"code":11253,"err_code":22009,"message":"limit","trace_id":"abc"}`)
		resp.Header.Set("Retry-After", "3")
		return resp
	}))
	err := c.Do(t.Context(), http.MethodPost, "/x", nil, nil)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("error = %v, want ErrRateLimited", err)
	}
	var apiErr *Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("error %v is not *Error", err)
	}
	want := Error{HTTPStatus: 429, Code: 22009, Message: "limit", TraceID: "abc", RetryAfter: 3 * time.Second}
	if *apiErr != want {
		t.Fatalf("Error = %+v, want %+v", *apiErr, want)
	}
	if n := len(f.apiRequests()); n != 1 {
		t.Fatalf("%d API requests, want 1 because failed requests are not retried", n)
	}

	c2, _ := newTestClient(tokenOK(func(*http.Request, string) *http.Response {
		return respond(http.StatusBadRequest, `{"err_code":40034005,"message":"expired"}`)
	}))
	if err := c2.Do(t.Context(), http.MethodPost, "/x", nil, nil); !errors.Is(err, ErrPassiveWindowClosed) {
		t.Fatalf("40034005 error = %v, want ErrPassiveWindowClosed", err)
	}
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	tests := []struct {
		name      string
		newClient func(f *fakeTransport) *Client
	}{
		{"default http.Client", func(f *fakeTransport) *Client {
			c := NewClient("app", "secret", WithTokenURL(testTokenURL))
			c.http.Transport = f
			return c
		}},
		{"injected http.Client without CheckRedirect", func(f *fakeTransport) *Client {
			return NewClient("app", "secret", WithTokenURL(testTokenURL), WithHTTPClient(&http.Client{Transport: f}))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeTransport{handle: func(r *http.Request, _ string) *http.Response {
				if r.URL.Host == "elsewhere.test" {
					return respond(http.StatusOK, `{"access_token":"tok","expires_in":"7200"}`)
				}
				resp := respond(http.StatusTemporaryRedirect, "")
				resp.Header.Set("Location", "https://elsewhere.test/token")
				return resp
			}}
			_, err := tt.newClient(f).Token(t.Context())
			if apiErr, ok := errors.AsType[*Error](err); !ok || apiErr.HTTPStatus != http.StatusTemporaryRedirect {
				t.Fatalf("Token error = %v, want an Error with HTTP status 307", err)
			}
			for _, r := range f.requests {
				if strings.HasPrefix(r.url, "https://elsewhere.test/") {
					t.Fatalf("the token request was sent again to %s", r.url)
				}
			}
		})
	}
}

func TestClientDoesNotPrintSecrets(t *testing.T) {
	// secret 正好 32 字节，签名私钥种子与之相同。
	const secret, token = "made-up-secret-for-print-test-32", "made-up-access-token-for-print-test"
	f := &fakeTransport{handle: func(*http.Request, string) *http.Response {
		return respond(http.StatusOK, `{"access_token":"`+token+`","expires_in":"7200"}`)
	}}
	c := NewClient("app", secret, WithHTTPClient(&http.Client{Transport: f}), WithTokenURL(testTokenURL))
	if _, err := c.Token(t.Context()); err != nil {
		t.Fatal(err)
	}
	values := []struct {
		name  string
		value any
	}{
		{"*Client", c},
		{"Client", *c},
		{"struct with an unexported *Client", struct{ client *Client }{c}},
		{"struct with an unexported Client", struct{ client Client }{*c}},
	}
	for _, v := range values {
		for _, verb := range fmtVerbs {
			if leaked := printedSecrets(fmt.Sprintf(verb, v.value), verb, secret, token); leaked != nil {
				t.Errorf("Sprintf(%q, %s) printed %q", verb, v.name, leaked)
			}
		}
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		if got := fmt.Sprintf(verb, c); got != "api.Client(app)" {
			t.Errorf("Sprintf(%q, client) = %s, want api.Client(app)", verb, got)
		}
	}
	var logged strings.Builder
	for _, h := range []slog.Handler{slog.NewTextHandler(&logged, nil), slog.NewJSONHandler(&logged, nil)} {
		slog.New(h).Info("request failed", "client", c, "holder", struct{ client *Client }{c})
	}
	if leaked := printedSecrets(logged.String(), "%+v", secret, token); leaked != nil {
		t.Errorf("slog printed %q", leaked)
	}
}

var fmtVerbs = []string{
	"%v", "%+v", "%#v", "%T", "%t", "%b", "%c", "%d", "%o", "%O", "%q", "%#q", "%+q", "%x", "%#x", "% x", "%X", "%U", "%#U",
	"%e", "%E", "%f", "%F", "%g", "%G", "%s", "%p", "%w",
}

// 字节切片按括号内数字比对，因为签名私钥比种子长。
func printedSecrets(out, verb string, secrets ...string) []string {
	var leaked []string
	for _, s := range secrets {
		forms := []string{s}
		for _, v := range []string{verb, "%v"} {
			if v == "%T" || v == "%p" {
				continue
			}
			for _, x := range []any{s, []byte(s)} {
				form := fmt.Sprintf(v, x)
				if i := strings.IndexByte(form, '{'); i >= 0 {
					form = strings.TrimSuffix(form[i+1:], "}")
				} else {
					form = strings.TrimSuffix(strings.TrimPrefix(form, "["), "]")
				}
				forms = append(forms, form)
			}
		}
		if slices.ContainsFunc(forms, func(form string) bool { return strings.Contains(out, form) }) {
			leaked = append(leaked, s)
		}
	}
	return leaked
}
