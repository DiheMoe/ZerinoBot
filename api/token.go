package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// 平台仅在过期前 60 秒内才下发新 token。
const refreshBefore = 60 * time.Second

const tokenFetchTimeout = 10 * time.Second

const tokenFetchAttempts = 3

type tokenCache struct {
	mu       sync.Mutex
	value    string
	expires  time.Time
	inflight *tokenFetch
}

type tokenFetch struct {
	done  chan struct{}
	value string
	err   error
}

// Token 返回当前有效的 access token，并发刷新会合并为一次请求，刷新失败且旧 token 未过期时降级返回旧值。
func (c *Client) Token(ctx context.Context) (string, error) {
	t := &c.secrets().token
	t.mu.Lock()
	if t.value != "" && time.Until(t.expires) > refreshBefore {
		v := t.value
		t.mu.Unlock()
		return v, nil
	}
	f := t.inflight
	if f == nil {
		f = &tokenFetch{done: make(chan struct{})}
		t.inflight = f
		go c.fetchToken(f)
	}
	t.mu.Unlock()
	select {
	case <-f.done:
		return f.value, f.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (c *Client) invalidateToken(tok string) {
	t := &c.secrets().token
	t.mu.Lock()
	if t.value == tok {
		t.value = ""
	}
	t.mu.Unlock()
}

func (c *Client) fetchToken(f *tokenFetch) {
	ctx, cancel := context.WithTimeout(context.Background(), tokenFetchTimeout)
	defer cancel()
	var value string
	var expires time.Time
	err := retry(ctx, tokenFetchAttempts, func(int) error {
		var err error
		value, expires, err = c.requestTokenOnce(ctx)
		return err
	})
	t := &c.secrets().token
	t.mu.Lock()
	if err == nil {
		t.value = value
		t.expires = expires
	} else if t.value != "" && time.Now().Before(t.expires) {
		value, err = t.value, nil
	}
	t.inflight = nil
	t.mu.Unlock()
	f.value, f.err = value, err
	close(f.done)
}

func (c *Client) requestTokenOnce(ctx context.Context) (string, time.Time, error) {
	payload, _ := json.Marshal(struct {
		AppID        string `json:"appId"`
		ClientSecret string `json:"clientSecret"`
	}{c.appID, c.secrets().secret})
	data, status, err := c.exchange(ctx, http.MethodPost, c.tokenURL, "", payload)
	if err != nil {
		return "", time.Time{}, prefixed("get access token", err)
	}
	var body struct {
		AccessToken string          `json:"access_token"`
		ExpiresIn   json.RawMessage `json:"expires_in"`
		Code        int             `json:"code"`
		Message     string          `json:"message"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return "", time.Time{}, malformedResponseError{fmt.Errorf("api: get access token: decode response: %w", err)}
	}
	// 该接口业务错误同样返回 HTTP 200。
	if body.Code != 0 || body.AccessToken == "" {
		msg := body.Message
		if msg == "" {
			msg = "response has no access_token"
		}
		return "", time.Time{}, &Error{HTTPStatus: status, Code: body.Code, Message: msg}
	}
	var secs uintOrString
	if err := json.Unmarshal(body.ExpiresIn, &secs); err != nil || secs <= 0 {
		return "", time.Time{}, malformedResponseError{fmt.Errorf("api: get access token: invalid expires_in %s", body.ExpiresIn)}
	}
	return body.AccessToken, time.Now().Add(durationOf(int64(secs), time.Second)), nil
}

func retry(ctx context.Context, attempts int, f func(attempt int) error) error {
	err := f(0)
	for attempt := 1; attempt < attempts && err != nil && retryable(err); attempt++ {
		if sleep(ctx, 500*time.Millisecond<<(attempt-1)) != nil {
			break
		}
		err = f(attempt)
	}
	return err
}

// malformedResponseError 标记平台已经应答、但响应格式不对的错误，这种错误不重试，因为再请求一次只会得到同样的响应。
type malformedResponseError struct{ error }

func (e malformedResponseError) Unwrap() error { return e.error }

func retryable(err error) bool {
	if errors.Is(err, ErrInvalid) {
		return false
	}
	if _, ok := errors.AsType[malformedResponseError](err); ok {
		return false
	}
	var apiErr *Error
	if errors.As(err, &apiErr) {
		return apiErr.HTTPStatus >= 500
	}
	return true
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
