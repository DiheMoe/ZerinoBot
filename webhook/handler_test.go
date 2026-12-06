package webhook_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/webhook"
)

// 取自官方文档“回调地址验证”示例。
const (
	appID             = "11111111"
	secret            = "DG5g3B4j9X2KOErG"
	platformSignature = "87befc99c42c651b3aac0278e71ada338433ae26fcb24307bdc5ad38c1adc2d01bcfcadc0842edac85e85205028a1132afe09280305f13aa6909ffc2d652c706"
)

type fakeApp struct {
	client *api.Client
	logger *slog.Logger

	mu  sync.Mutex
	got []*event.Payload
}

func newFakeApp(key string) *fakeApp {
	return &fakeApp{client: api.NewClient(appID, key), logger: slog.New(slog.DiscardHandler)}
}

func (a *fakeApp) AppID() string { return appID }

func (a *fakeApp) API() *api.Client { return a.client }

func (a *fakeApp) Logger() *slog.Logger { return a.logger }

func (a *fakeApp) Dispatch(_ context.Context, p *event.Payload) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.got = append(a.got, p)
	return nil
}

func (a *fakeApp) dispatched() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.got)
}

func post(t testing.TB, h http.Handler, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/callback", strings.NewReader(body))
	req.Header.Set("X-Bot-Appid", appID)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func signed(body string) map[string]string {
	return signedBy(secret, time.Now(), body)
}

func signedBy(key string, at time.Time, body string) map[string]string {
	ts := strconv.FormatInt(at.Unix(), 10)
	return map[string]string{
		"X-Signature-Timestamp": ts,
		"X-Signature-Ed25519":   sign(key, ts, []byte(body)),
	}
}

func sign(key, ts string, body []byte) string {
	return api.NewClient(appID, key).Sign(ts, body)
}

const (
	eventBody      = `{"op":0,"id":"C2C_MESSAGE_CREATE:1","t":"C2C_MESSAGE_CREATE","d":{"id":"m1","content":"hi"}}`
	validationBody = `{"d":{"plain_token":"Arq0D5A61EgUu4OxUvOp","event_ts":"1725442341"},"op":13}`
)

func TestValidation(t *testing.T) {
	b := newFakeApp(secret)
	rec := post(t, webhook.NewHandler(b), validationBody, signed(validationBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	var resp struct {
		PlainToken string `json:"plain_token"`
		Signature  string `json:"signature"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.PlainToken != "Arq0D5A61EgUu4OxUvOp" || resp.Signature != platformSignature {
		t.Fatalf("response = %+v", resp)
	}
	if b.dispatched() != 0 {
		t.Fatal("validation request was dispatched")
	}
}

func TestDispatch(t *testing.T) {
	const d = `{ "id":"m1",  "content":"\u4f60\u597d", "author":{"user_openid":"u1"} }`
	body := `{"op":0,"id":"C2C_MESSAGE_CREATE:1","t":"C2C_MESSAGE_CREATE","d":` + d + `}`
	b := newFakeApp(secret)
	rec := post(t, webhook.NewHandler(b), body, signed(body))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"op":12}` {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	if b.dispatched() != 1 {
		t.Fatalf("dispatched %d payloads, want 1", b.dispatched())
	}
	if p := b.got[0]; p.Type != event.TypeC2CMessage || string(p.Data) != d {
		t.Fatalf("dispatched t %q with d %s, want %q with d %s", p.Type, p.Data, event.TypeC2CMessage, d)
	}
}

func TestRejectedRequests(t *testing.T) {
	otherSig := signed(`{"op":0}`)
	tests := []struct {
		name    string
		appID   string
		body    string
		headers map[string]string
		opts    []webhook.Option
		want    int
	}{
		{"unknown app", "999", eventBody, signed(eventBody), nil, http.StatusNotFound},
		{"signature of another body", appID, eventBody, otherSig, nil, http.StatusUnauthorized},
		{
			name:    "body too large",
			appID:   appID,
			body:    eventBody,
			headers: signed(eventBody),
			opts:    []webhook.Option{webhook.WithMaxBodySize(10)},
			want:    http.StatusRequestEntityTooLarge,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newFakeApp(secret)
			req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/callback", strings.NewReader(tt.body))
			req.Header.Set("X-Bot-Appid", tt.appID)
			for k, v := range tt.headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			webhook.NewHandler(b, tt.opts...).ServeHTTP(rec, req)
			if rec.Code != tt.want || b.dispatched() != 0 {
				t.Fatalf("status = %d, dispatched = %d, want %d and 0", rec.Code, b.dispatched(), tt.want)
			}
		})
	}
}

func TestStalledBody(t *testing.T) {
	tests := []struct {
		name  string
		appID string
		want  int
	}{
		{"known app", appID, http.StatusRequestTimeout},
		{"unknown app", "999", http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ln := &pipeListener{conns: make(chan net.Conn), closed: make(chan struct{})}
				srv := &http.Server{Handler: webhook.NewHandler(newFakeApp(secret), webhook.WithLogger(slog.New(slog.DiscardHandler)))}
				go func() { _ = srv.Serve(ln) }()
				defer func() { _ = srv.Shutdown(context.Background()) }()
				client, server := net.Pipe()
				defer client.Close()
				ln.conns <- server
				if _, err := fmt.Fprintf(client, "POST /callback HTTP/1.1\r\nHost: bot\r\nX-Bot-Appid: %s\r\nContent-Length: 100\r\n\r\n{", tt.appID); err != nil {
					t.Fatal(err)
				}
				if err := client.SetReadDeadline(time.Now().Add(time.Minute)); err != nil {
					t.Fatal(err)
				}
				resp, err := http.ReadResponse(bufio.NewReader(client), nil)
				if err != nil {
					t.Fatalf("no response within a minute: %v", err)
				}
				resp.Body.Close()
				if resp.StatusCode != tt.want {
					t.Fatalf("status = %d, want %d", resp.StatusCode, tt.want)
				}
			})
		})
	}
}

// net.Pipe 阻塞属于持久阻塞，可在 testing/synctest 中运行 http.Server。
type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	close(l.closed)
	return nil
}

func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{} }

const (
	timestampRejected = "webhook signature timestamp out of range"
)

func TestMaxSkew(t *testing.T) {
	custom := []webhook.Option{webhook.WithMaxSkew(time.Minute)}
	off := []webhook.Option{webhook.WithMaxSkew(time.Minute), webhook.WithMaxSkew(0)}
	tests := []struct {
		name string
		at   time.Duration // 签名时间戳比现在晚多少，负数表示比现在早
		opts []webhook.Option
		want int
	}{
		{"default, signed 9 minutes ago", -9 * time.Minute, nil, http.StatusOK},
		{"default, signed 11 minutes ago", -11 * time.Minute, nil, http.StatusUnauthorized},
		{"default, signed 11 minutes in the future", 11 * time.Minute, nil, http.StatusUnauthorized},
		{"custom skew, signed 2 minutes ago", -2 * time.Minute, custom, http.StatusUnauthorized},
		{"check turned off, signed 2 hours ago", -2 * time.Hour, off, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newFakeApp(secret)
			rec := post(t, webhook.NewHandler(b, tt.opts...), eventBody, signedBy(secret, time.Now().Add(tt.at), eventBody))
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
			if wantDispatched := tt.want == http.StatusOK; (b.dispatched() == 1) != wantDispatched {
				t.Fatalf("dispatched = %d, want the payload dispatched: %v", b.dispatched(), wantDispatched)
			}
		})
	}
}

func TestValidationIsNotSubjectToMaxSkew(t *testing.T) {
	b := newFakeApp(secret)
	rec := post(t, webhook.NewHandler(b), validationBody, signedBy(secret, time.Now().Add(-24*time.Hour), validationBody))
	if rec.Code != http.StatusOK || b.dispatched() != 0 {
		t.Fatalf("status = %d, dispatched = %d, want 200 and 0", rec.Code, b.dispatched())
	}
	if !strings.Contains(rec.Body.String(), platformSignature) {
		t.Fatalf("response = %s, want the signature of the validation request", rec.Body)
	}
}

func TestTimestampThatIsNotANumberIsNotLogged(t *testing.T) {
	// 签名覆盖时间戳与请求体直接拼接，将消息前段挪入时间戳头仍可过验签，日志不得泄露它。
	const moved = "secret message"
	ts := strconv.FormatInt(time.Now().Unix(), 10) + moved
	var logs bytes.Buffer
	b := newFakeApp(secret)
	h := webhook.NewHandler(b, webhook.WithLogger(slog.New(slog.NewJSONHandler(&logs, nil))))
	rec := post(t, h, eventBody, map[string]string{
		"X-Signature-Timestamp": ts,
		"X-Signature-Ed25519":   sign(secret, ts, []byte(eventBody)),
	})
	if rec.Code != http.StatusUnauthorized || b.dispatched() != 0 {
		t.Fatalf("status = %d, dispatched = %d, want 401 and 0", rec.Code, b.dispatched())
	}
	if got, want := warnings(t, logs.Bytes()), []string{timestampRejected + " appid=" + appID}; !slices.Equal(got, want) {
		t.Fatalf("Warn logs = %q, want %q", got, want)
	}
	if strings.Contains(logs.String(), moved) {
		t.Fatalf("logs = %s, want no part of the timestamp header", logs.String())
	}
}

func warnings(t *testing.T, logs []byte) []string {
	t.Helper()
	var got []string
	for line := range bytes.Lines(logs) {
		var rec struct{ Level, Msg, Appid string }
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Level == "WARN" {
			got = append(got, rec.Msg+" appid="+rec.Appid)
		}
	}
	return got
}

func FuzzHandler(f *testing.F) {
	f.Add([]byte(eventBody), "", true)
	f.Add([]byte(validationBody), "", true)
	f.Add([]byte(`{"op":13,"d":{"plain_token":"a","event_ts":"1"}}`), "", false)
	f.Add([]byte(`[1]`), "", true)
	f.Add([]byte(eventBody), "00", false)
	f.Fuzz(func(t *testing.T, body []byte, sig string, signs bool) {
		const maxBodySize = 1 << 10
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		headers := map[string]string{"X-Signature-Timestamp": ts, "X-Signature-Ed25519": sig}
		if signs {
			headers = signed(string(body))
		}
		b := newFakeApp(secret)
		rec := post(t, webhook.NewHandler(b, webhook.WithMaxBodySize(maxBodySize)), string(body), headers)
		valid := signs || strings.EqualFold(sig, sign(secret, ts, body))
		switch {
		case len(body) > maxBodySize:
			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("body of %d bytes: status = %d, want 413", len(body), rec.Code)
			}
		case !valid:
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("invalid signature: status = %d, want 401", rec.Code)
			}
		case rec.Code != http.StatusOK && rec.Code != http.StatusBadRequest:
			t.Fatalf("valid signature: status = %d, want 200 or 400", rec.Code)
		}
		if rec.Code != http.StatusOK && b.dispatched() != 0 {
			t.Fatalf("status = %d, but the payload was dispatched", rec.Code)
		}
	})
}

type nopApp struct{ client *api.Client }

func (nopApp) AppID() string { return appID }

func (a nopApp) API() *api.Client { return a.client }

func (nopApp) Logger() *slog.Logger { return slog.Default() }

func (nopApp) Dispatch(context.Context, *event.Payload) error { return nil }

func BenchmarkHandlerDispatch(b *testing.B) {
	h := webhook.NewHandler(nopApp{api.NewClient(appID, secret)})
	headers := signed(eventBody)
	b.ReportAllocs()
	for b.Loop() {
		if rec := post(b, h, eventBody, headers); rec.Code != http.StatusOK {
			b.Fatalf("status = %d", rec.Code)
		}
	}
}
