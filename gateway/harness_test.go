package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/store"
)

const testURL = "ws://gateway.test/websocket"

const testToken = "TOKEN-9f8e7d"

const readySessionID = "f1e2d3c4-b5a6-4978-8a9b-0c1d2e3f4a5b"

func golden(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// 限制重连请求次数，防止 synctest 下死循环重连耗尽内存。
const maxRequests = 50

func gatewayBotJSON(shards int, limit string) string {
	if limit == "" {
		limit = `{"total":1000,"remaining":1000,"reset_after":86400000,"max_concurrency":1}`
	}
	return fmt.Sprintf(`{"url":%q,"shards":%d,"session_start_limit":%s}`, testURL, shards, limit)
}

func respond(body string) func(int) (string, error) {
	return func(int) (string, error) { return body, nil }
}

type fakeAPI struct {
	t testing.TB

	mu         sync.Mutex
	token      func(n int) string
	tokens     int
	gatewayBot func(n int) (string, error)
	requests   int
	stop       context.CancelFunc // 停止 Run，由 harness.run 设置
}

func (a *fakeAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	respond := func(s string) *http.Response {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(s)), Request: r}
	}
	isToken := r.URL.Host == "token.test"
	if !isToken && (r.Method != http.MethodGet || r.URL.Path != "/gateway/bot") {
		return nil, fmt.Errorf("unexpected request %s %s", r.Method, r.URL)
	}
	a.mu.Lock()
	n := &a.requests
	if isToken {
		n = &a.tokens
	}
	*n++
	count, token, gatewayBot, stop := *n, a.token, a.gatewayBot, a.stop
	a.mu.Unlock()
	if count > maxRequests {
		a.t.Errorf("%s requested more than %d times, Run is reconnecting in a loop", r.URL, maxRequests)
		if stop != nil {
			stop()
		}
		return nil, errors.New("too many requests")
	}
	if isToken {
		if token == nil {
			return respond(`{"access_token":"` + testToken + `","expires_in":"7200"}`), nil
		}
		return respond(token(count)), nil
	}
	resp, err := gatewayBot(count)
	if err != nil {
		return nil, err
	}
	return respond(resp), nil
}

func (a *fakeAPI) gatewayBotRequests() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.requests
}

func savedAt(id string, seq int64) savedSession {
	return savedSession{SessionID: id, Seq: seq, Intents: DefaultIntents}
}

var earlier = savedAt("session-1", 9)

type stored struct {
	shard, total int
	savedSession
}

type testStore struct {
	store.Store
	t *testing.T

	mu    sync.Mutex
	ops   map[string]func(ctx context.Context) error // 由 on 设置
	saves []stored                                   // 每次成功的保存
}

func newTestStore(t *testing.T) *testStore {
	return &testStore{Store: store.NewMemory(), t: t, ops: make(map[string]func(context.Context) error)}
}

func (s *testStore) on(op string, f func(ctx context.Context) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ops[op] = f
}

func (s *testStore) before(ctx context.Context, op, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.HasPrefix(key, "zerino:app:gateway:") {
		if _, err := shardOf(key); err != nil {
			s.t.Errorf("%s: %v", op, err)
			return err
		}
	}
	s.mu.Lock()
	f := s.ops[op]
	s.mu.Unlock()
	if f != nil {
		return f(ctx)
	}
	return nil
}

func (s *testStore) Set(ctx context.Context, key string, val []byte, ttl time.Duration) error {
	if err := s.before(ctx, "Set", key); err != nil {
		return err
	}
	if err := s.Store.Set(ctx, key, val, ttl); err != nil {
		return err
	}
	if k, err := shardOf(key); err == nil {
		var saved savedSession
		if err := json.Unmarshal(val, &saved); err != nil {
			s.t.Errorf("saved %q: %v", val, err)
		}
		s.mu.Lock()
		s.saves = append(s.saves, stored{k[0], k[1], saved})
		s.mu.Unlock()
	}
	return nil
}

func (s *testStore) SetNX(ctx context.Context, key string, val []byte, ttl time.Duration) (bool, error) {
	if err := s.before(ctx, "SetNX", key); err != nil {
		return false, err
	}
	return s.Store.SetNX(ctx, key, val, ttl)
}

func (s *testStore) CompareAndSwap(ctx context.Context, key string, oldVal, newVal []byte, ttl time.Duration) (bool, error) {
	if err := s.before(ctx, "CompareAndSwap", key); err != nil {
		return false, err
	}
	return s.Store.CompareAndSwap(ctx, key, oldVal, newVal, ttl)
}

func (s *testStore) putSession(t *testing.T, saved savedSession) {
	t.Helper()
	data, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Set(t.Context(), "zerino:app:gateway:0:1", data, 0); err != nil {
		t.Fatal(err)
	}
}

func (s *testStore) saved() []stored {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.saves)
}

func stuck(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func shardOf(key string) ([2]int, error) {
	var k [2]int
	if _, err := fmt.Sscanf(key, "zerino:app:gateway:%d:%d", &k[0], &k[1]); err != nil || key != fmt.Sprintf("zerino:app:gateway:%d:%d", k[0], k[1]) {
		return k, fmt.Errorf("unexpected key %q", key)
	}
	return k, nil
}

type logRecord struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

type logSink struct {
	mu      sync.Mutex
	records []logRecord
}

func (s *logSink) all() []logRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.records)
}

func (s *logSink) find(level slog.Level, msg string) []logRecord {
	var out []logRecord
	for _, r := range s.all() {
		if r.level == level && r.msg == msg {
			out = append(out, r)
		}
	}
	return out
}

type logHandler struct {
	sink  *logSink
	attrs []slog.Attr
}

func (h *logHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *logHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]string)
	for _, a := range h.attrs {
		attrs[a.Key] = a.Value.String()
	}
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	h.sink.mu.Lock()
	defer h.sink.mu.Unlock()
	h.sink.records = append(h.sink.records, logRecord{r.Level, r.Message, attrs})
	return nil
}

func (h *logHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return &logHandler{sink: h.sink, attrs: append(slices.Clip(h.attrs), as...)}
}

func (h *logHandler) WithGroup(string) slog.Handler { return h }

type gatewayMsg struct {
	Op int             `json:"op"`
	D  json.RawMessage `json:"d"`
}

func (sc *serverConn) expect(t *testing.T, op int) gatewayMsg {
	t.Helper()
	f := sc.next(t)
	if f.opcode != frameText {
		t.Fatalf("client sent frame opcode %d, want a text message with op %d", f.opcode, op)
	}
	var m gatewayMsg
	if err := json.Unmarshal(f.payload, &m); err != nil {
		t.Fatalf("client sent %q: %v", f.payload, err)
	}
	if m.Op != op {
		t.Fatalf("client sent op %d with d %s, want op %d", m.Op, m.D, op)
	}
	return m
}

func (sc *serverConn) dispatch(t *testing.T, s int64, typ, id, d string) {
	t.Helper()
	sc.send(t, fmt.Sprintf(`{"op":0,"s":%d,"t":%q,"id":%q,"d":%s}`, s, typ, id, d))
}

func (sc *serverConn) message(t *testing.T, s int64, msgID string) {
	t.Helper()
	sc.dispatch(t, s, "C2C_MESSAGE_CREATE", "C2C_MESSAGE_CREATE:"+msgID, c2cMessage(msgID))
}

func c2cMessage(msgID string) string {
	return `{"id":"` + msgID + `","author":{"id":"U1","user_openid":"U1"},"content":"你好","message_type":0,"timestamp":"2026-12-02T10:00:00+08:00"}`
}

type harness struct {
	t       *testing.T
	srv     *fakeServer
	api     *fakeAPI
	store   *testStore
	logs    *logSink // gateway 的日志
	botLogs *logSink // Bot 的日志
	bot     *zerino.Bot
	g       *gateway

	mu     sync.Mutex
	events []event.Event // 到达 Bot 的 handler 的事件
}

func newHarness(t *testing.T) *harness {
	h := &harness{
		t:       t,
		srv:     newFakeServer(t),
		api:     &fakeAPI{t: t},
		store:   newTestStore(t),
		logs:    &logSink{},
		botLogs: &logSink{},
	}
	h.bot = zerino.New("app", "secret",
		zerino.WithHTTPClient(&http.Client{Transport: h.api}),
		zerino.WithBaseURL("https://api.test"),
		zerino.WithTokenURL("https://token.test/app/getAppAccessToken"),
		zerino.WithStore(h.store),
		zerino.WithLogger(slog.New(&logHandler{sink: h.botLogs})),
	)
	h.bot.Use(h.record)
	if err := h.bot.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := h.bot.Shutdown(ctx); err != nil {
			t.Errorf("shutdown bot: %v", err)
		}
	})
	h.g = &gateway{bot: h.bot, sessions: h.bot.StoreFor(sessionArea)}
	h.g.cfg = newConfig([]Option{WithTransport(h.srv.transport()), WithLogger(slog.New(&logHandler{sink: h.logs}))})
	return h
}

func (h *harness) record(next zerino.Handler) zerino.Handler {
	return func(c *zerino.Ctx) error {
		h.mu.Lock()
		h.events = append(h.events, c.Event())
		h.mu.Unlock()
		return next(c)
	}
}

func (h *harness) handled() []event.Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.events)
}

func (h *harness) run(ctx context.Context) <-chan error {
	if h.api.gatewayBot == nil {
		h.api.gatewayBot = respond(gatewayBotJSON(1, ""))
	}
	ctx, cancel := context.WithCancel(ctx)
	h.t.Cleanup(cancel)
	h.api.mu.Lock()
	h.api.stop = cancel
	h.api.mu.Unlock()
	h.srv.stopRun(cancel)
	ch := make(chan error, 1)
	go func() {
		defer cancel()
		ch <- h.g.run(ctx)
	}()
	return ch
}

func (h *harness) start() (stop func()) {
	ctx, cancel := context.WithCancel(h.t.Context())
	done := h.run(ctx)
	return func() {
		h.t.Helper()
		cancel()
		if err := <-done; err != nil {
			h.t.Fatalf("Run = %v, want nil after the ctx is canceled", err)
		}
	}
}

type connResult struct {
	stable bool
	err    error
}

func (h *harness) connect(ctx context.Context, s *shard) <-chan connResult {
	ch := make(chan connResult, 1)
	go func() {
		stable, err := s.connect(ctx, testURL)
		ch <- connResult{stable, err}
	}()
	return ch
}

func (h *harness) startConnect(s *shard) (stop func() connResult) {
	ctx, cancel := context.WithCancel(h.t.Context())
	done := h.connect(ctx, s)
	return func() connResult {
		cancel()
		return <-done
	}
}

func checkLogs(t *testing.T, logs *logSink, secrets ...string) {
	t.Helper()
	for _, r := range logs.all() {
		if r.attrs["appid"] != "app" || r.attrs["shard"] == "" {
			t.Errorf("log %q has attrs %v, want appid and shard", r.msg, r.attrs)
		}
		for _, v := range r.attrs {
			for _, s := range append(secrets, testToken) {
				if bytes.Contains([]byte(v), []byte(s)) {
					t.Errorf("log %q leaks %q: %v", r.msg, s, r.attrs)
				}
			}
		}
	}
}
