package zerinotest

import (
	"bytes"
	"cmp"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/message"
	"github.com/DiheMoe/ZerinoBot/webhook"
)

const (
	appID    = "zerinotest-app"
	secret   = "zerinotest-secret"
	baseURL  = "https://api.zerinotest.invalid"
	tokenURL = "https://token.zerinotest.invalid/app/getAppAccessToken"

	botMemberOpenID = "ZERINOTESTBOT"
)

const uploadHost = "upload.zerinotest.invalid"

const blockSize = 5 << 20

const waitTimeout = 10 * time.Second

// 跨 Harness 共享计数，避免多实例模拟时事件与消息 ID 碰撞。
var nextID atomic.Int64

// Request 是机器人发给平台 OpenAPI 的单个请求。
type Request struct {
	Method string
	Path   string
	Query  string // 不含前导问号
	Body   json.RawMessage
}

// String 返回包含方法、路径（及查询串）与请求体的单行描述。
func (r Request) String() string {
	s := r.Method + " " + r.Path
	if r.Query != "" {
		s += "?" + r.Query
	}
	if len(r.Body) > 0 {
		s += " " + string(r.Body)
	}
	return s
}

// Sent 是机器人成功发出的消息（流式消息汇总为一条，取最新流式分片内容）。
type Sent struct {
	GroupOpenID string
	UserOpenID  string
	Text        string
	Keyboard    *message.Keyboard
	Passive     bool
	MsgType     int    // 平台的 msg_type：0 文字、2 Markdown、6 正在输入、7 富媒体、8 卡片，流式消息为 0
	MsgID       string // 被动回复的 msg_id
	EventID     string // 被动回复的 event_id
	MsgSeq      int64  // 被动回复的 msg_seq
	Request     Request
}

// Harness 在测试中运行一个连接假平台的 Bot。
// 注入事件的方法只能在测试主 goroutine 调用，其余方法并发安全，handler 内请使用 t.Error 或返回错误。
type Harness struct {
	t       testing.TB
	bot     *zerino.Bot
	handler http.Handler

	mu        sync.Mutex
	requests  []Request
	sent      []Sent
	streams   map[string]int
	failNext  *api.Error
	stubs     []stub
	seq       int
	failures  []failure
	usedSeqs  map[string]bool
	handled   map[string]chan struct{}
	responded map[string]chan struct{}
}

// New 创建并启动连接假平台的 Bot，opts 可覆盖默认配置（如 [zerino.WithStore]、[zerino.WithLogger]）。
// 测试结束时自动关停 Bot，超时未退出则测试失败。
func New(t testing.TB, setup func(b *zerino.Bot), opts ...zerino.Option) *Harness {
	t.Helper()
	h := &Harness{
		t:         t,
		streams:   make(map[string]int),
		usedSeqs:  make(map[string]bool),
		handled:   make(map[string]chan struct{}),
		responded: make(map[string]chan struct{}),
	}
	// 先注册 report 使其在 shutdown 之后运行，以便捕获关停期间的错误和桩使用状态。
	t.Cleanup(h.report)
	discard := slog.New(slog.DiscardHandler)
	base := []zerino.Option{
		zerino.WithHTTPClient(&http.Client{Transport: transport{h}}),
		zerino.WithBaseURL(baseURL),
		zerino.WithTokenURL(tokenURL),
		zerino.WithLogger(discard),
	}
	b := zerino.New(appID, secret, append(base, opts...)...)
	b.Use(h.track)
	if setup != nil {
		setup(b)
	}
	if err := b.Start(t.Context()); err != nil {
		t.Fatalf("zerinotest: start bot: %v", err)
	}
	h.bot = b
	h.handler = webhook.NewHandler(b, webhook.WithLogger(discard))
	t.Cleanup(h.shutdown)
	return h
}

func (h *Harness) shutdown() {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.bot.Shutdown(ctx) }()
	var err error
	select {
	case err = <-done:
	case <-time.After(2 * waitTimeout):
		h.t.Errorf("zerinotest: the bot did not shut down within %v after the test ended: a handler is still running although its context was cancelled, or a WithOnError function or an OnStop hook has not returned. "+
			"A handler that waits for something must also return when c.Done() is closed, and a test that holds a handler must release it in a t.Cleanup registered after zerinotest.New", 2*waitTimeout)
		return
	}
	if err != nil {
		h.t.Errorf("zerinotest: shutdown bot: %v", err)
	}
}

// Bot 返回已启动的被测 Bot。
func (h *Harness) Bot() *zerino.Bot { return h.bot }

// GroupAtMessage 注入一条群 @ 消息事件并等待处理完成。
func (h *Harness) GroupAtMessage(groupOpenID, memberOpenID, text string) {
	h.t.Helper()
	h.PushAndWait(&event.GroupAtMessage{
		Message: event.Message{
			MsgID:     newID("msg"),
			Author:    event.Author{ID: memberOpenID, MemberOpenID: memberOpenID},
			Content:   " " + text,
			Timestamp: event.Time{Time: time.Now()},
		},
		GroupOpenID: groupOpenID,
	})
}

// GroupMessage 注入一条 [event.GroupMessage] 事件并等待处理完成，toMe 为 true 时补全 @ 机器人标记与 Mentions。
func (h *Harness) GroupMessage(groupOpenID, memberOpenID, text string, toMe bool) {
	h.t.Helper()
	m := &event.GroupMessage{
		Message: event.Message{
			MsgID:     newID("msg"),
			Author:    event.Author{ID: memberOpenID, MemberOpenID: memberOpenID},
			Content:   text,
			Timestamp: event.Time{Time: time.Now()},
		},
		GroupOpenID: groupOpenID,
	}
	if toMe {
		me := event.Mention{ID: botMemberOpenID, MemberOpenID: botMemberOpenID, Bot: true, IsYou: true, Scope: "single"}
		m.Content = me.Tag() + " " + text
		m.Mentions = []event.Mention{me}
	}
	h.PushAndWait(m)
}

// C2CMessage 注入一条单聊消息事件并等待处理完成。
func (h *Harness) C2CMessage(userOpenID, text string) {
	h.t.Helper()
	h.PushAndWait(&event.C2CMessage{Message: event.Message{
		MsgID:     newID("msg"),
		Author:    event.Author{ID: userOpenID, UserOpenID: userOpenID},
		Content:   text,
		Timestamp: event.Time{Time: time.Now()},
	}})
}

// GroupInteraction 注入一次群按钮回调交互并等待处理与回应完成。
func (h *Harness) GroupInteraction(groupOpenID, memberOpenID, buttonData string) {
	h.t.Helper()
	h.PushAndWait(&event.Interaction{
		InteractionID:     newID("interaction"),
		Kind:              event.InteractionButton,
		Scene:             event.SceneGroup,
		GroupOpenID:       groupOpenID,
		GroupMemberOpenID: memberOpenID,
		Timestamp:         event.Time{Time: time.Now()},
		Data:              event.InteractionData{Resolved: event.InteractionResolved{ButtonData: buttonData}},
	})
}

// C2CInteraction 注入一次单聊按钮回调交互并等待处理与回应完成。
func (h *Harness) C2CInteraction(userOpenID, buttonData string) {
	h.t.Helper()
	h.PushAndWait(&event.Interaction{
		InteractionID: newID("interaction"),
		Kind:          event.InteractionButton,
		Scene:         event.SceneC2C,
		UserOpenID:    userOpenID,
		Timestamp:     event.Time{Time: time.Now()},
		Data:          event.InteractionData{Resolved: event.InteractionResolved{ButtonData: buttonData}},
	})
}

// PushAndWait 注入事件并等待处理（及需要回应的交互回应）完成，10 秒超时或同 ID 重复等待则测试失败。
// 重复推送请用 [Harness.Push]，其余约定同 Push。
func (h *Harness) PushAndWait(ev event.Event) {
	h.t.Helper()
	p := h.payloadOf(ev)
	var responded chan struct{}
	if it, ok := ev.(*event.Interaction); ok && it.NeedsResponse() {
		if it.InteractionID == "" {
			h.t.Fatalf("zerinotest: interaction in event %q has no InteractionID, so the bot cannot respond to it", p.ID)
		}
		responded = h.expect(h.responded, it.InteractionID)
	}
	handled := h.deliver(p, true)
	if !wait(handled) {
		h.t.Fatalf("zerinotest: event %q was not handled within %v, it may have been dropped as a duplicate push", p.ID, waitTimeout)
	}
	if responded != nil && !wait(responded) {
		h.t.Fatalf("zerinotest: interaction in event %q was not responded to within %v", p.ID, waitTimeout)
	}
}

// Push 经 webhook 投递事件并在收到响应后立即返回（不等待 handler 完成），适合模拟重复推送或并发推送。
// ev.ID() 为空时自动生成新 ID，自建消息事件须自行填写 MsgID、发送者 ID 及群 ID，投递失败则测试失败。
func (h *Harness) Push(ev event.Event) {
	h.t.Helper()
	h.deliver(h.payloadOf(ev), false)
}

func (h *Harness) payloadOf(ev event.Event) *event.Payload {
	h.t.Helper()
	if ev.Type() == "" {
		h.t.Fatalf("zerinotest: event %q has no type, and the bot cannot decode an event without a type", ev.ID())
	}
	d, err := json.Marshal(ev)
	if err != nil {
		h.t.Fatalf("zerinotest: encode %s event %q: %v", ev.Type(), ev.ID(), err)
	}
	id := ev.ID()
	if id == "" {
		id = newID(ev.Type())
	}
	return &event.Payload{Op: event.OpDispatch, ID: id, Type: ev.Type(), Data: d}
}

func (h *Harness) deliver(p *event.Payload, waiting bool) chan struct{} {
	h.t.Helper()
	body, err := json.Marshal(p)
	if err != nil {
		h.t.Fatalf("zerinotest: encode payload: %v", err)
	}
	// 事件可能在 webhook 返回前就已处理完，须先登记 channel。
	h.mu.Lock()
	handled, busy := h.handled[p.ID]
	if !busy {
		handled = make(chan struct{})
		h.handled[p.ID] = handled
	}
	h.mu.Unlock()
	if busy && waiting {
		h.t.Fatalf("zerinotest: event %q is still being handled, or the bot dropped it as a duplicate push and it will never be handled. "+
			"Harness tells events apart by their event ID, so give this event another ID, or use Push to push it again", p.ID)
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/callback", bytes.NewReader(body))
	req.Header.Set("X-Bot-Appid", appID)
	req.Header.Set("X-Signature-Timestamp", ts)
	req.Header.Set("X-Signature-Ed25519", h.bot.API().Sign(ts, body))
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		h.t.Fatalf("zerinotest: webhook returned %d for event %q: %s", rec.Code, p.ID, rec.Body)
	}
	return handled
}

// Requests 按顺序返回发出的 OpenAPI 请求（不含获取 token 和上传到对象存储的 PUT）。
func (h *Harness) Requests() []Request {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.requests)
}

// Sent 按顺序返回成功发出的消息（不含上传直发消息，流式消息合并为一条）。
func (h *Harness) Sent() []Sent {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.sent)
}

// Texts 返回与 [Harness.Sent] 等长同序的消息正文列表。
func (h *Harness) Texts() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var texts []string
	for _, s := range h.sent {
		texts = append(texts, s.Text)
	}
	return texts
}

// Stub 为精确匹配 method 和 path（不含查询串）的请求添加顺序响应，最后一个响应会持续复用。
// 测试结束时若有未命中的响应则失败（跳过测试除外），优先级低于 [Harness.FailNext]。
func (h *Harness) Stub(method, path string, status int, body string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stubs = append(h.stubs, stub{method: method, path: path, status: status, body: body})
}

type stub struct {
	method, path string
	status       int
	body         string
	given        bool
}

func (h *Harness) stubFor(method, path string) *stub {
	var last *stub
	for i := range h.stubs {
		a := &h.stubs[i]
		if a.method != method || a.path != path {
			continue
		}
		if !a.given {
			a.given = true
			return a
		}
		last = a
	}
	return last
}

// FailNext 使下一次 OpenAPI 请求返回错误 e，测试结束时未被消费则失败（跳过测试除外）。
// 仅作用于单次请求，因此带 MsgID 回复遇 5xx 会经由 api.Client 自动重试成功。
func (h *Harness) FailNext(e *api.Error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failNext = e
}

// Errors 取出并清空迄今记录的 handler 错误与 panic（panic 记为 [*zerino.PanicError]），未取走的错误会在测试结束时导致失败。
func (h *Harness) Errors() []error {
	h.mu.Lock()
	defer h.mu.Unlock()
	var errs []error
	for _, f := range h.failures {
		errs = append(errs, f.err)
	}
	h.failures = nil
	return errs
}

type failure struct {
	event string
	err   error
}

func (h *Harness) track(next zerino.Handler) zerino.Handler {
	return func(c *zerino.Ctx) (err error) {
		ev := c.Event()
		defer func() {
			// 记录 panic 后原样重新 panic，保持 Bot 的 recover 与 OnError 链路不变。
			r := recover()
			failed := err
			if r != nil {
				failed = &zerino.PanicError{Value: r, Stack: debug.Stack()}
			}
			h.finish(ev, failed)
			if r != nil {
				panic(r)
			}
		}()
		return next(c)
	}
}

func (h *Harness) finish(ev event.Event, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err != nil {
		h.failures = append(h.failures, failure{event: fmt.Sprintf("%s event %q", ev.Type(), ev.ID()), err: err})
	}
	if ch, ok := h.handled[ev.ID()]; ok {
		close(ch)
		delete(h.handled, ev.ID())
	}
}

func (h *Harness) report() {
	h.t.Helper()
	h.mu.Lock()
	failures := h.failures
	h.failures = nil
	answers := slices.Clone(h.stubs)
	failNext := h.failNext
	h.mu.Unlock()
	for _, f := range failures {
		h.t.Errorf("zerinotest: %s failed and the test did not check the error with Errors: %v", f.event, f.err)
	}
	if h.t.Skipped() {
		return
	}
	type route struct{ method, path string }
	total := make(map[route]int)
	for _, a := range answers {
		total[route{a.method, a.path}]++
	}
	nth := make(map[route]int)
	for _, a := range answers {
		r := route{a.method, a.path}
		nth[r]++
		if a.given {
			continue
		}
		which := fmt.Sprintf("the answer (status %d)", a.status)
		if total[r] > 1 {
			which = fmt.Sprintf("answer %d (status %d) of the %d answers", nth[r], a.status, total[r])
		}
		h.t.Errorf("zerinotest: no request used %s that Stub set for %s %s. "+
			"The method or the path is not exactly what the bot requests, or the bot never made this request", which, a.method, a.path)
	}
	if failNext != nil {
		h.t.Errorf("zerinotest: the bot made no OpenAPI request after FailNext, so no request failed with the error (status %d, code %d) that FailNext set", failNext.HTTPStatus, failNext.Code)
	}
}

func newID(prefix string) string {
	return prefix + ":zerinotest-" + strconv.FormatInt(nextID.Add(1), 10)
}

func (h *Harness) expect(waiting map[string]chan struct{}, id string) chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	ch := make(chan struct{})
	waiting[id] = ch
	return ch
}

func wait(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	case <-time.After(waitTimeout):
		return false
	}
}

type transport struct{ h *Harness }

func (tr transport) RoundTrip(r *http.Request) (resp *http.Response, err error) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
		_ = r.Body.Close()
	}
	// 与真实的 Transport 一样拒绝已结束的 ctx，否则在已取消或超时的 Ctx 上发请求的 bug 在测试里会被掩盖。
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if r.URL.String() == tokenURL {
		return httpResponse(http.StatusOK, `{"access_token":"zerinotest-token","expires_in":"7200"}`), nil
	}
	if r.URL.Host == uploadHost {
		resp := httpResponse(http.StatusOK, "")
		// UploadMediaImage 把对象存储返回的 ETag 当作文件的 MD5 交给 complete。
		sum := md5.Sum(body)
		resp.Header.Set("ETag", `"`+hex.EncodeToString(sum[:])+`"`)
		return resp, nil
	}
	h := tr.h
	h.mu.Lock()
	defer h.mu.Unlock()
	req := Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: json.RawMessage(body)}
	h.requests = append(h.requests, req)
	defer func() { h.noteSent(req, resp) }()
	if id, ok := strings.CutPrefix(r.URL.Path, "/interactions/"); ok {
		if ch, ok := h.responded[id]; ok {
			close(ch)
			delete(h.responded, id)
		}
	}
	if e := h.failNext; e != nil {
		h.failNext = nil
		failed, _ := json.Marshal(struct {
			ErrCode int    `json:"err_code"`
			Message string `json:"message"`
			TraceID string `json:"trace_id"`
		}{e.Code, e.Message, e.TraceID})
		return httpResponse(e.HTTPStatus, string(failed)), nil
	}
	if a := h.stubFor(r.Method, r.URL.Path); a != nil {
		return httpResponse(a.status, a.body), nil
	}
	h.seq++
	switch {
	case strings.HasSuffix(r.URL.Path, "/upload_prepare"):
		return prepared(body, h.seq), nil
	case strings.HasSuffix(r.URL.Path, "/files"):
		return httpResponse(http.StatusOK, fmt.Sprintf(`{"file_uuid":"zerinotest-uuid-%d","file_info":"zerinotest-file-%d","ttl":300}`, h.seq, h.seq)), nil
	case strings.HasPrefix(r.URL.Path, "/v2/users/") && strings.HasSuffix(r.URL.Path, "/stream_messages"):
		var chunk struct {
			StreamMsgID string `json:"stream_msg_id"`
		}
		_ = json.Unmarshal(body, &chunk)
		id := chunk.StreamMsgID
		if id == "" {
			id = fmt.Sprintf("zerinotest-stream-%d", h.seq)
		}
		return httpResponse(http.StatusOK, sentBody(id, h.seq)), nil
	case strings.HasSuffix(r.URL.Path, "/messages"):
		if h.reusesSeq(body) {
			// 错误码和文字是真实平台对用过的序号的回应。
			return httpResponse(http.StatusBadRequest, `{"code":40054005,"err_code":40054005,"message":"消息被去重，请检查请求msgseq"}`), nil
		}
		return httpResponse(http.StatusOK, sentBody(fmt.Sprintf("zerinotest-msg-%d", h.seq), h.seq)), nil
	case r.URL.Path == "/v2/generate_url_link":
		return httpResponse(http.StatusOK, fmt.Sprintf(`{"data":{"url":"https://share.zerinotest.invalid/%d"}}`, h.seq)), nil
	case r.URL.Path == "/v2/media-images/prepare":
		return httpResponse(http.StatusOK, fmt.Sprintf(`{"upload_id":"zerinotest-image-upload-%d","presigned_url":"https://%s/zerinotest-image-upload-%d"}`, h.seq, uploadHost, h.seq)), nil
	case r.URL.Path == "/v2/media-images/complete":
		return httpResponse(http.StatusOK, fmt.Sprintf(`{"image_id":"zerinotest-image-%d","url":"qqbot-media://zerinotest-image-%d","preview_url":"https://%s/zerinotest-image-%d","ttl":7776000}`, h.seq, h.seq, uploadHost, h.seq)), nil
	case r.Method == http.MethodGet && listKey(r.URL.Path) != "":
		return httpResponse(http.StatusOK, fmt.Sprintf(`{%q:[]}`, listKey(r.URL.Path))), nil
	}
	return httpResponse(http.StatusOK, `{}`), nil
}

// reusesSeq 像真实平台一样记下被动回复用过的序号，报告 body 是不是又用了同一条消息上用过的序号。
func (h *Harness) reusesSeq(body []byte) bool {
	var f messageFields
	_ = json.Unmarshal(body, &f)
	if f.MsgID == "" && f.EventID == "" {
		return false
	}
	key := f.MsgID + "\x00" + f.EventID + "\x00" + strconv.FormatInt(f.MsgSeq, 10)
	if h.usedSeqs[key] {
		return true
	}
	h.usedSeqs[key] = true
	return false
}

type messageFields struct {
	MsgType int    `json:"msg_type"`
	MsgID   string `json:"msg_id"`
	EventID string `json:"event_id"`
	MsgSeq  int64  `json:"msg_seq"`
}

func (h *Harness) noteSent(r Request, resp *http.Response) {
	parts := strings.Split(r.Path, "/")
	if r.Method != http.MethodPost || len(parts) != 5 || resp.StatusCode/100 != 2 {
		return
	}
	var body messageFields
	_ = json.Unmarshal(r.Body, &body)
	s := Sent{
		Request: r, Passive: body.MsgID != "" || body.EventID != "",
		MsgType: body.MsgType, MsgID: body.MsgID, EventID: body.EventID, MsgSeq: body.MsgSeq,
	}
	switch parts[2] {
	case "groups":
		s.GroupOpenID = parts[3]
	case "users":
		s.UserOpenID = parts[3]
	default:
		return
	}
	switch parts[4] {
	case "messages":
		var m struct {
			Content  string `json:"content"`
			Markdown struct {
				Content string `json:"content"`
			} `json:"markdown"`
			Keyboard *wireKeyboard `json:"keyboard"`
		}
		_ = json.Unmarshal(r.Body, &m)
		s.Text = cmp.Or(m.Content, m.Markdown.Content)
		if k := m.Keyboard; k != nil {
			s.Keyboard = &message.Keyboard{TemplateID: k.ID, Rows: k.Content.Rows}
		}
		h.sent = append(h.sent, s)
	case "stream_messages":
		var chunk struct {
			StreamMsgID string `json:"stream_msg_id"`
			ContentRaw  string `json:"content_raw"`
		}
		_ = json.Unmarshal(r.Body, &chunk)
		s.Text = chunk.ContentRaw
		id := chunk.StreamMsgID
		if id != "" {
			if i, ok := h.streams[id]; ok {
				h.sent[i] = s
				return
			}
		} else {
			body, _ := io.ReadAll(resp.Body)
			resp.Body = io.NopCloser(bytes.NewReader(body))
			var created struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(body, &created)
			id = created.ID
		}
		if id != "" {
			h.streams[id] = len(h.sent)
		}
		h.sent = append(h.sent, s)
	}
}

type wireKeyboard struct {
	ID      string `json:"id"`
	Content struct {
		Rows []message.Row `json:"rows"`
	} `json:"content"`
}

func listKey(path string) string {
	switch path[strings.LastIndexByte(path, '/')+1:] {
	case "members":
		return "members"
	case "member_blacklist":
		return "users"
	case "join_request_list":
		return "list"
	case "join_approval_strategy":
		return "strategies"
	case "media-images":
		return "images"
	}
	return ""
}

func prepared(req []byte, seq int) *http.Response {
	var p struct {
		FileSize string `json:"file_size"`
	}
	var size int64
	err := json.Unmarshal(req, &p)
	if err == nil {
		size, err = strconv.ParseInt(p.FileSize, 10, 64)
	}
	if err != nil || size <= 0 {
		return httpResponse(http.StatusBadRequest, `{"message":"zerinotest: invalid file_size"}`)
	}
	id := fmt.Sprintf("zerinotest-upload-%d", seq)
	var parts []string
	for off := int64(0); off < size; off += blockSize {
		i := len(parts) + 1
		parts = append(parts, fmt.Sprintf(`{"index":%d,"presigned_url":"https://%s/%s/%d","block_size":"%d"}`, i, uploadHost, id, i, min(blockSize, size-off)))
	}
	return httpResponse(http.StatusOK, fmt.Sprintf(`{"upload_id":%q,"block_size":"%d","parts":[%s],"upload_config":{"concurrency":1,"retry_timeout":300,"retry_delay":1}}`, id, blockSize, strings.Join(parts, ",")))
}

func sentBody(id string, seq int) string {
	return fmt.Sprintf(`{"id":%q,"timestamp":%q,"ext_info":{"ref_idx":"REFIDX_zerinotest-%d"}}`, id, time.Now().Format(time.RFC3339), seq)
}

func httpResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}
