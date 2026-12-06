package api

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DiheMoe/ZerinoBot/message"
)

type partUploadPlatform struct {
	prepare string
	put     func(r *http.Request) *http.Response
	finish  func(body string) *http.Response
}

func (p *partUploadPlatform) handle(r *http.Request, body string) *http.Response {
	switch {
	case r.URL.Host == "cos.test":
		if ct := r.Header.Get("Content-Type"); ct != "" {
			return respond(http.StatusBadRequest, "unexpected Content-Type "+ct)
		}
		if p.put != nil {
			return p.put(r)
		}
		return respond(http.StatusOK, "")
	case strings.HasSuffix(r.URL.Path, "/upload_prepare"):
		return respond(http.StatusOK, p.prepare)
	case strings.HasSuffix(r.URL.Path, "/upload_part_finish"):
		if p.finish != nil {
			return p.finish(body)
		}
		return respond(http.StatusOK, `{}`)
	case strings.HasSuffix(r.URL.Path, "/files"):
		return respond(http.StatusOK, `{"file_uuid":"uuid-1","file_info":"info-1","ttl":86400,"raw_url":"https://cos.test/raw"}`)
	}
	return respond(http.StatusNotFound, "")
}

func newPartUploadClient(p *partUploadPlatform) (*Client, *fakeTransport) {
	return newTestClient(tokenOK(p.handle))
}

func prepared(blockSize, n int, config string) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = fmt.Sprintf(`{"index":%d,"presigned_url":"https://cos.test/up-1/%d","block_size":"%d"}`, i, i, blockSize)
	}
	body := fmt.Sprintf(`{"upload_id":"up-1","block_size":"%d","parts":[%s]`, blockSize, strings.Join(parts, ","))
	if config != "" {
		body += `,"upload_config":` + config
	}
	return body + "}"
}

func countRequests(f *fakeTransport, method, suffix string) int {
	n := 0
	for _, r := range f.apiRequests() {
		if r.method == method && strings.HasSuffix(r.url, suffix) {
			n++
		}
	}
	return n
}

func TestUploadByReader(t *testing.T) {
	prepare := `{"upload_id":"up-1","block_size":"4","parts":[` +
		`{"index":2,"presigned_url":"https://cos.test/up-1/2"},` +
		`{"index":1,"presigned_url":"https://cos.test/up-1/1"},` +
		`{"index":0,"presigned_url":"https://cos.test/up-1/0"}]}`
	c, f := newPartUploadClient(&partUploadPlatform{prepare: prepare})
	req := MediaUpload{Media: message.Media{Kind: message.KindVideo, FileName: "a.mp4", Reader: strings.NewReader("0123456789"), Size: 10}}
	up, err := c.UploadGroupMedia(t.Context(), "g1", req)
	if err != nil {
		t.Fatal(err)
	}
	if up != (UploadedMedia{FileUUID: "uuid-1", FileInfo: "info-1", TTL: 24 * time.Hour, RawURL: "https://cos.test/raw"}) {
		t.Fatalf("UploadedMedia = %+v", up)
	}
	prefix := testBaseURL + "/v2/groups/g1"
	want := []recorded{
		{
			method: http.MethodPost,
			url:    prefix + "/upload_prepare",
			auth:   "QQBot tok",
			body: `{"file_type":2,"file_size":"10","file_name":"a.mp4"` +
				`,"md5":"781e5e245d69b566979b86e28d23f2c7"` +
				`,"sha1":"87acec17cd9dcd20a716cc2cf67417b71c8a7016"` +
				`,"md5_10m":"781e5e245d69b566979b86e28d23f2c7"}`,
		},
		{method: http.MethodPut, url: "https://cos.test/up-1/0", auth: "", body: "0123"},
		{
			method: http.MethodPost,
			url:    prefix + "/upload_part_finish",
			auth:   "QQBot tok",
			body:   `{"upload_id":"up-1","part_index":0,"block_size":"4","md5":"eb62f6b9306db575c2d596b1279627a4"}`,
		},
		{method: http.MethodPut, url: "https://cos.test/up-1/1", auth: "", body: "4567"},
		{
			method: http.MethodPost,
			url:    prefix + "/upload_part_finish",
			auth:   "QQBot tok",
			body:   `{"upload_id":"up-1","part_index":1,"block_size":"4","md5":"6562c5c1f33db6e05a082a88cddab5ea"}`,
		},
		{method: http.MethodPut, url: "https://cos.test/up-1/2", auth: "", body: "89"},
		{
			method: http.MethodPost,
			url:    prefix + "/upload_part_finish",
			auth:   "QQBot tok",
			body:   `{"upload_id":"up-1","part_index":2,"block_size":"2","md5":"7647966b7343c29048673252e490f736"}`,
		},
		{
			method: http.MethodPost,
			url:    prefix + "/files",
			auth:   "QQBot tok",
			body:   `{"file_type":2,"srv_send_msg":false,"file_name":"a.mp4","upload_id":"up-1"}`,
		},
	}
	if got := f.apiRequests(); !slices.Equal(got, want) {
		t.Fatalf("requests = %+v\nwant %+v", got, want)
	}
}

func TestUploadWithMeasuredPrepare(t *testing.T) {
	file := make([]byte, 12582912)
	for i := range file {
		file[i] = byte(i % 251)
	}
	hexMD5 := func(b []byte) string { s := md5.Sum(b); return hex.EncodeToString(s[:]) }
	prepare := strings.NewReplacer("https://qqbot-file-upload-1251316161.cos.accelerate.myqcloud.com", "https://cos.test").Replace(golden(t, "v2_upload_prepare_12mb.measured.json"))
	c, f := newPartUploadClient(&partUploadPlatform{prepare: prepare})
	if _, err := c.UploadC2CMedia(
		t.Context(),
		"u1",
		MediaUpload{Media: message.Media{Kind: message.KindFile, FileName: "a.bin", Reader: bytes.NewReader(file), Size: int64(len(file))}},
	); err != nil {
		t.Fatal(err)
	}
	var steps, want []string
	for _, r := range f.apiRequests() {
		switch {
		case r.method == http.MethodPut:
			u, _ := url.Parse(r.url)
			steps = append(steps, fmt.Sprintf("PUT %d bytes with MD5 %s to %s", len(r.body), hexMD5([]byte(r.body)), u.Path))
		case strings.HasSuffix(r.url, "/upload_part_finish"):
			steps = append(steps, "finish "+r.body)
		}
	}
	for _, p := range []struct{ index, off, size int }{{1, 0, 10485760}, {2, 10485760, 2097152}} {
		b := file[p.off : p.off+p.size]
		want = append(want,
			fmt.Sprintf("PUT %d bytes with MD5 %s to /robot_upload/1234567890/upload_2_2/part_%d", len(b), hexMD5(b), p.index),
			fmt.Sprintf(`finish {"upload_id":"upload_2_2","part_index":%d,"block_size":"%d","md5":"%s"}`, p.index, p.size, hexMD5(b)))
	}
	if !slices.Equal(steps, want) {
		t.Fatalf("steps = %q\nwant %q", steps, want)
	}
}

func TestUploadRetriesParts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		puts := make(map[string]int)
		finishes := 0
		p := &partUploadPlatform{
			prepare: prepared(2, 2, `{"concurrency":1,"retry_timeout":10,"retry_delay":2}`),
			put: func(r *http.Request) *http.Response {
				mu.Lock()
				defer mu.Unlock()
				puts[r.URL.Path]++
				if r.URL.Path == "/up-1/1" && puts[r.URL.Path] <= 2 {
					return respond(http.StatusServiceUnavailable, "")
				}
				return respond(http.StatusOK, "")
			},
			finish: func(string) *http.Response {
				mu.Lock()
				defer mu.Unlock()
				finishes++
				switch finishes {
				case 1:
					return nil
				case 2:
					return respond(http.StatusInternalServerError, `{"code":850012,"message":"large file upload, bdh need retry"}`)
				}
				return respond(http.StatusOK, `{}`)
			},
		}
		c, f := newPartUploadClient(p)
		start := time.Now()
		_, err := c.UploadGroupMedia(
			t.Context(),
			"g1",
			MediaUpload{Media: message.Media{Kind: message.KindFile, FileName: "a.txt", Reader: strings.NewReader("abcd"), Size: 4}},
		)
		if err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed != 8*time.Second {
			t.Fatalf("upload took %v, want 8s", elapsed)
		}
		var got []string
		for _, r := range f.apiRequests() {
			got = append(got, r.method+" "+strings.TrimPrefix(r.url, testBaseURL))
		}
		want := []string{
			"POST /v2/groups/g1/upload_prepare",
			"PUT https://cos.test/up-1/0",
			"POST /v2/groups/g1/upload_part_finish",
			"POST /v2/groups/g1/upload_part_finish",
			"POST /v2/groups/g1/upload_part_finish",
			"PUT https://cos.test/up-1/1",
			"PUT https://cos.test/up-1/1",
			"PUT https://cos.test/up-1/1",
			"POST /v2/groups/g1/upload_part_finish",
			"POST /v2/groups/g1/files",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("requests = %q\nwant %q", got, want)
		}
	})
}

func TestUploadGivesUpOnPart(t *testing.T) {
	tests := []struct {
		name         string
		config       string
		put, finish  []int // 依次返回的状态码，用完之后一直返回最后一个
		wantPuts     int
		wantFinishes int
		wantElapsed  time.Duration
	}{
		{"default config", "", []int{503}, []int{200}, 300, 0, 299 * time.Second},
		{
			name:         "part_finish retry timeout starts when the PUT succeeds",
			config:       `{"retry_timeout":3,"retry_delay":1}`,
			put:          []int{503, 503, 200},
			finish:       []int{502},
			wantPuts:     3,
			wantFinishes: 3,
			wantElapsed:  4 * time.Second,
		},
		{"PUT 429 is not retried", `{"retry_timeout":3,"retry_delay":1}`, []int{429}, []int{200}, 1, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var puts, finishes atomic.Int32
				next := func(codes []int, n *atomic.Int32) *http.Response {
					return respond(codes[min(int(n.Add(1)), len(codes))-1], `{}`)
				}
				p := &partUploadPlatform{
					prepare: prepared(2, 1, tt.config),
					put:     func(*http.Request) *http.Response { return next(tt.put, &puts) },
					finish:  func(string) *http.Response { return next(tt.finish, &finishes) },
				}
				c, f := newPartUploadClient(p)
				start := time.Now()
				_, err := c.UploadGroupMedia(
					t.Context(),
					"g1",
					MediaUpload{Media: message.Media{Kind: message.KindFile, FileName: "a.txt", Reader: strings.NewReader("ab"), Size: 2}},
				)
				failed, fromPut := tt.put[len(tt.put)-1], true
				if failed == http.StatusOK {
					failed, fromPut = tt.finish[len(tt.finish)-1], false
				}
				var storageErr *StorageError
				var apiErr *Error
				if fromPut {
					if !errors.As(err, &storageErr) || storageErr.HTTPStatus != failed || errors.As(err, &apiErr) {
						t.Fatalf("error = %v, want a StorageError with status %d", err, failed)
					}
				} else if !errors.As(err, &apiErr) || apiErr.HTTPStatus != failed {
					t.Fatalf("error = %v, want an *Error with status %d", err, failed)
				}
				if errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrRateLimited) {
					t.Fatalf("error = %v, want neither ErrUnauthorized nor ErrRateLimited", err)
				}
				if int(puts.Load()) != tt.wantPuts || int(finishes.Load()) != tt.wantFinishes || countRequests(f, http.MethodPost, "/files") != 0 {
					t.Fatalf("%d PUTs and %d part_finish calls, want %d and %d and no files call", puts.Load(), finishes.Load(), tt.wantPuts, tt.wantFinishes)
				}
				if elapsed := time.Since(start); elapsed != tt.wantElapsed {
					t.Fatalf("upload took %v, want %v", elapsed, tt.wantElapsed)
				}
			})
		})
	}
}

func newTimeoutClient(handle func(r *http.Request, body string) *http.Response) (*Client, *fakeTransport) {
	f := &fakeTransport{handle: tokenOK(handle)}
	c := NewClient("app", "secret", WithHTTPClient(&http.Client{Transport: f, Timeout: 30 * time.Second}), WithBaseURL(testBaseURL), WithTokenURL(testTokenURL))
	return c, f
}

type putFunc = func(*http.Request) *http.Response

func hang(r *http.Request) *http.Response {
	<-r.Context().Done()
	return nil
}

func after(d time.Duration, answer func() *http.Response) putFunc {
	return func(r *http.Request) *http.Response {
		select {
		case <-time.After(d):
			return answer()
		case <-r.Context().Done():
			return nil
		}
	}
}

func httpStatus(code int) func() *http.Response {
	return func() *http.Response { return respond(code, "") }
}

func TestUploadPartIsBoundedByItsRetryTimeout(t *testing.T) {
	partTimedOut := errors.New("part timed out")
	tests := []struct {
		name          string
		callerTimeout time.Duration // 调用方 ctx 的时限，为 0 表示没有时限
		put           []putFunc     // 依次响应每次 PUT，用完之后一直用最后一个
		wantPuts      int
		wantElapsed   time.Duration
		wantErr       error
	}{
		{"PUT longer than the client timeout", 0, []putFunc{after(200*time.Second, httpStatus(http.StatusOK))}, 1, 200 * time.Second, nil},
		{"PUT never finishes", 0, []putFunc{hang}, 1, 300 * time.Second, partTimedOut},
		{"caller deadline before the part deadline", 10 * time.Second, []putFunc{hang}, 1, 10 * time.Second, context.DeadlineExceeded},
		{
			name:          "503 after 7 seconds each time",
			callerTimeout: 0,
			put:           []putFunc{after(7*time.Second, httpStatus(http.StatusServiceUnavailable))},
			wantPuts:      38,
			wantElapsed:   300 * time.Second,
			wantErr:       &StorageError{HTTPStatus: http.StatusServiceUnavailable},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var puts atomic.Int32
				p := &partUploadPlatform{
					prepare: prepared(2, 1, `{"retry_timeout":300,"retry_delay":1}`),
					put: func(r *http.Request) *http.Response {
						n := int(puts.Add(1))
						return tt.put[min(n, len(tt.put))-1](r)
					},
				}
				c, f := newTimeoutClient(p.handle)
				ctx := t.Context()
				if tt.callerTimeout != 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tt.callerTimeout)
					defer cancel()
				}
				start := time.Now()
				_, err := c.UploadGroupMedia(
					ctx,
					"g1",
					MediaUpload{Media: message.Media{Kind: message.KindFile, FileName: "a.txt", Reader: strings.NewReader("ab"), Size: 2}},
				)
				if elapsed := time.Since(start); int(puts.Load()) != tt.wantPuts || elapsed != tt.wantElapsed {
					t.Fatalf("%d PUTs in %v, want %d in %v", puts.Load(), elapsed, tt.wantPuts, tt.wantElapsed)
				}
				var wantStorage, gotStorage *StorageError
				switch {
				case tt.wantErr == nil:
					if err != nil || countRequests(f, http.MethodPost, "/files") != 1 {
						t.Fatalf("UploadGroupMedia error = %v, want a finished upload", err)
					}
				case tt.wantErr == partTimedOut:
					want := "api: upload part 0: did not finish within the retry timeout of 5m0s"
					if err == nil || err.Error() != want || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
						t.Fatalf("UploadGroupMedia error = %v, want %q not matching context.DeadlineExceeded while the caller's ctx is alive", err, want)
					}
				case errors.As(tt.wantErr, &wantStorage):
					if !errors.As(err, &gotStorage) || gotStorage.HTTPStatus != wantStorage.HTTPStatus {
						t.Fatalf("UploadGroupMedia error = %v, want a StorageError with status %d", err, wantStorage.HTTPStatus)
					}
				default:
					if !errors.Is(err, tt.wantErr) || strings.Contains(err.Error(), "retry timeout") {
						t.Fatalf("UploadGroupMedia error = %v, want one matching %v", err, tt.wantErr)
					}
				}
				if tt.wantErr != nil {
					if n := countRequests(f, http.MethodPost, "/upload_part_finish"); n != 0 {
						t.Fatalf("%d part_finish calls, want 0", n)
					}
				}
			})
		})
	}
}

func TestUploadStopsOtherPartsOnError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, stopped := make(chan struct{}), make(chan struct{})
		p := &partUploadPlatform{
			prepare: prepared(1, 4, `{"concurrency":2}`),
			put: func(r *http.Request) *http.Response {
				switch r.URL.Path {
				case "/up-1/0":
					defer close(stopped)
					close(started)
					<-r.Context().Done()
					return nil
				case "/up-1/1":
					<-started
					return respond(http.StatusForbidden, "")
				}
				return respond(http.StatusOK, "")
			},
		}
		c, f := newPartUploadClient(p)
		start := time.Now()
		_, err := c.UploadGroupMedia(
			t.Context(),
			"g1",
			MediaUpload{Media: message.Media{Kind: message.KindFile, FileName: "a.txt", Reader: strings.NewReader("abcd"), Size: 4}},
		)
		var storageErr *StorageError
		if !errors.As(err, &storageErr) || storageErr.HTTPStatus != http.StatusForbidden {
			t.Fatalf("error = %v, want the 403 of part 1", err)
		}
		select {
		case <-stopped:
		default:
			t.Fatal("the PUT of part 0 was still running when the upload returned")
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("upload returned after %v, want at once when part 1 fails", elapsed)
		}
		if n := countRequests(f, http.MethodPut, ""); n != 2 {
			t.Fatalf("%d PUTs, want 2 because parts 2 and 3 never start", n)
		}
		if n := countRequests(f, http.MethodPost, "/upload_part_finish") + countRequests(f, http.MethodPost, "/files"); n != 0 {
			t.Fatalf("%d part_finish and files calls, want 0", n)
		}
	})
}

func FuzzPlan(f *testing.F) {
	f.Add([]byte(golden(f, "v2_upload_prepare_12mb.measured.json")), int64(12582912))
	f.Add([]byte(prepared(4, 3, `{"concurrency":1000,"retry_timeout":86400}`)), int64(10))
	f.Add([]byte(`{"upload_id":"up-1","block_size":"4","parts":[`+
		`{"index":2,"presigned_url":"https://cos.test/2"},{"index":1,"presigned_url":"https://cos.test/1"},{"index":3,"presigned_url":"https://cos.test/3"}]}`), int64(10))
	f.Fuzz(func(t *testing.T, body []byte, size int64) {
		var w wirePrepared
		if size <= 0 || json.Unmarshal(body, &w) != nil {
			return
		}
		plan, err := w.plan(size)
		if err != nil {
			return
		}
		var end int64
		for _, p := range plan.parts {
			if p.off != end || p.size <= 0 || p.size > maxPartBlockSize {
				t.Fatalf("part %d holds %d bytes from %d, want 1 to %d bytes from %d", p.index, p.size, p.off, maxPartBlockSize, end)
			}
			end += p.size
		}
		if end != size || plan.concurrency < 1 || plan.concurrency > maxPartConcurrency || plan.retryTimeout > maxPartRetryTimeout {
			t.Fatalf("parts end at %d with concurrency %d and retryTimeout %v, want %d, 1..%d, <=%v",
				end, plan.concurrency, plan.retryTimeout, size, maxPartConcurrency, maxPartRetryTimeout)
		}
	})
}

func TestUploadPutErrorText(t *testing.T) {
	p := &partUploadPlatform{
		// retry_delay 大于 retry_timeout，失败后立即结束。
		prepare: `{"upload_id":"up-1","block_size":"2"` +
			`,"parts":[{"index":0,"presigned_url":"https://cos.test/up-1/0?sign=secret-sig#secret-frag"}]` +
			`,"upload_config":{"retry_timeout":1,"retry_delay":2}}`,
		put: func(*http.Request) *http.Response { return nil },
	}
	c, _ := newPartUploadClient(p)
	_, err := c.UploadGroupMedia(
		t.Context(),
		"g1",
		MediaUpload{Media: message.Media{Kind: message.KindFile, FileName: "a.txt", Reader: strings.NewReader("ab"), Size: 2}},
	)
	if !errors.Is(err, errNetwork) {
		t.Fatalf("error = %v, want errNetwork", err)
	}
	msg := err.Error()
	if strings.Contains(msg, "secret") || !strings.Contains(msg, `"https://cos.test/up-1/0"`) {
		t.Fatalf("error = %q, want URL without query or fragment", msg)
	}
}

func redirected() *http.Response {
	resp := respond(http.StatusFound, "")
	resp.Header.Set("Location", "https://cos.test/elsewhere")
	return resp
}

func TestUploadDoesNotFollowStorageRedirect(t *testing.T) {
	p := &partUploadPlatform{prepare: prepared(2, 1, ""), put: func(*http.Request) *http.Response { return redirected() }}
	c, f := newPartUploadClient(p)
	_, err := c.UploadGroupMedia(
		t.Context(),
		"g1",
		MediaUpload{Media: message.Media{Kind: message.KindFile, FileName: "a.txt", Reader: strings.NewReader("ab"), Size: 2}},
	)
	var se *StorageError
	if !errors.As(err, &se) || se.HTTPStatus != http.StatusFound {
		t.Fatalf("error = %v, want a StorageError with status 302", err)
	}
	for _, r := range f.apiRequests() {
		if strings.HasSuffix(r.url, "/elsewhere") {
			t.Fatalf("followed the redirect: %+v", r)
		}
	}
	if n := countRequests(f, http.MethodPut, "/up-1/0"); n != 1 {
		t.Fatalf("%d PUTs, want 1 because a redirect is not retried", n)
	}
}
