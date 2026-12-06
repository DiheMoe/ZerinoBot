package zerino

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/DiheMoe/ZerinoBot/event"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

type apiCall struct {
	Method string
	Path   string
	Body   string
}

type fakeAPI struct {
	mu    sync.Mutex
	calls []apiCall
	seq   int

	hook func(ctx context.Context, call apiCall) error
}

func (f *fakeAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Host == "token.test" {
		return response(http.StatusOK, `{"access_token":"tok","expires_in":"7200"}`), nil
	}
	call := apiCall{Method: r.Method, Path: r.URL.Path, Body: string(body)}
	f.calls = append(f.calls, call)
	if f.hook != nil {
		f.mu.Unlock()
		err := f.hook(r.Context(), call)
		f.mu.Lock()
		if err != nil {
			return nil, err
		}
	}
	f.seq++
	switch {
	case strings.HasSuffix(r.URL.Path, "/files"):
		return response(http.StatusOK, fmt.Sprintf(`{"file_uuid":"uuid-%d","file_info":"info-%d","ttl":300}`, f.seq, f.seq)), nil
	case strings.HasSuffix(r.URL.Path, "/messages"):
		return response(
			http.StatusOK,
			fmt.Sprintf(`{"id":"sent-%d","timestamp":"2026-12-01T12:08:54+08:00","ext_info":{"ref_idx":"REFIDX_%d"}}`, f.seq, f.seq),
		), nil
	case strings.HasSuffix(r.URL.Path, "/stream_messages"):
		return response(http.StatusOK, `{"id":"stream-1"}`), nil
	}
	return response(http.StatusOK, `{}`), nil
}

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func newTestBot(opts ...Option) (*Bot, *fakeAPI) {
	return newAppBot("app", opts...)
}

func newAppBot(appID string, opts ...Option) (*Bot, *fakeAPI) {
	f := &fakeAPI{}
	base := []Option{
		WithHTTPClient(&http.Client{Transport: f}),
		WithBaseURL("https://api.test"),
		WithTokenURL("https://token.test/app/getAppAccessToken"),
		WithLogger(slog.New(slog.DiscardHandler)),
	}
	return New(appID, "secret", append(base, opts...)...), f
}

type recorder[T any] struct {
	mu    sync.Mutex
	items []T
}

func (r *recorder[T]) add(v T) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items = append(r.items, v)
}

func (r *recorder[T]) all() []T {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.items)
}

func noErrors(t *testing.T, errs *recorder[error]) {
	t.Helper()
	if err := errors.Join(errs.all()...); err != nil {
		t.Fatal(err)
	}
}

func noop(*Ctx) error { return nil }

func counted() (Handler, *atomic.Int32) {
	var n atomic.Int32
	return func(*Ctx) error {
		n.Add(1)
		return nil
	}, &n
}

func start(t *testing.T, b *Bot) {
	t.Helper()
	if err := b.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func stop(t *testing.T, b *Bot) {
	t.Helper()
	if err := b.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func await[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(time.Minute):
		t.Fatalf("%s did not return within a minute", what)
		var zero T
		return zero
	}
}

func dispatch(t *testing.T, b *Bot, p *event.Payload) {
	t.Helper()
	if err := b.Dispatch(t.Context(), p); err != nil {
		t.Fatalf("Dispatch(%s) = %v", p.ID, err)
	}
}

func dispatchTo(ctx context.Context, m *Manager, appID string, p *event.Payload) error {
	b, ok := m.Bot(appID)
	if !ok {
		return ErrUnknownApp
	}
	return b.Dispatch(ctx, p)
}

func payload(typ, id string, d any) *event.Payload {
	raw, err := json.Marshal(d)
	if err != nil {
		panic(err)
	}
	return &event.Payload{Op: event.OpDispatch, ID: typ + ":" + id, Type: typ, Data: raw}
}

func groupMsg(id, member, text string) *event.Payload {
	return payload(event.TypeGroupAtMessage, id, map[string]any{
		"id":           "msg-" + id,
		"group_openid": "g1",
		"author":       map[string]any{"member_openid": member},
		"content":      " " + text,
		"timestamp":    time.Now().Format(time.RFC3339),
	})
}
