package zerino

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/message"
)

func (f *fakeAPI) recorded() []apiCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func c2cMsg(id, user, text string) *event.Payload {
	return payload(event.TypeC2CMessage, id, map[string]any{
		"id":        "msg-" + id,
		"author":    map[string]any{"user_openid": user},
		"content":   text,
		"timestamp": time.Now().Format(time.RFC3339),
	})
}

func groupInteraction(id string, kind event.InteractionKind) *event.Payload {
	return payload(event.TypeInteraction, id, map[string]any{
		"id":                  "it-" + id,
		"type":                kind,
		"scene":               event.SceneGroup,
		"group_openid":        "g1",
		"group_member_openid": "m1",
		"timestamp":           time.Now().Format(time.RFC3339),
	})
}

func runOne(t *testing.T, b *Bot, p *event.Payload) {
	t.Helper()
	start(t, b)
	dispatch(t, b, p)
	synctest.Wait()
	stop(t, b)
}

func checkCalls(t *testing.T, f *fakeAPI, want []apiCall) {
	t.Helper()
	if got := f.recorded(); !slices.Equal(got, want) {
		t.Fatalf("API calls = %+v\nwant %+v", got, want)
	}
}

func TestReplySeqIsCountedPerEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, f := newTestBot()
		var errs recorder[error]
		b.OnCommand("ask").Handle(func(c *Ctx) error {
			errs.add(c.Reply("a"))
			_, err := c.ReplyMessage(message.Text("b"))
			errs.add(err)
			s, err := c.Stream(api.StreamText)
			if err == nil {
				err = s.Write(c, "c")
			}
			errs.add(err)
			return nil
		})
		start(t, b)
		dispatch(t, b, c2cMsg("1", "u1", "ask"))
		dispatch(t, b, c2cMsg("2", "u1", "ask"))
		synctest.Wait()
		stop(t, b)
		noErrors(t, &errs)
		var want []apiCall
		for _, id := range []string{"msg-1", "msg-2"} {
			want = append(want,
				apiCall{"POST", "/v2/users/u1/messages", `{"msg_type":0,"content":"a","msg_id":"` + id + `","msg_seq":1}`},
				apiCall{"POST", "/v2/users/u1/messages", `{"msg_type":0,"content":"b","msg_id":"` + id + `","msg_seq":2}`},
				apiCall{
					"POST",
					"/v2/users/u1/stream_messages",
					`{"input_mode":"replace","input_state":1,"index":0,"content_type":"text","content_raw":"c","msg_id":"` + id + `","msg_seq":3}`,
				},
			)
		}
		checkCalls(t, f, want)
	})
}

func TestConcurrentRepliesUseDistinctSeq(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, f := newTestBot()
		const n = 20
		var errs recorder[error]
		b.OnCommand("ping").Handle(func(c *Ctx) error {
			derived := c.WithContext(context.WithValue(c, probeKey{}, "derived"))
			var wg sync.WaitGroup
			for i := range n {
				rc := c
				if i%2 == 1 {
					rc = derived
				}
				wg.Go(func() { errs.add(rc.Reply("pong")) })
			}
			wg.Wait()
			return nil
		})
		runOne(t, b, groupMsg("1", "m1", "ping"))
		noErrors(t, &errs)
		var seqs []int64
		for _, call := range f.recorded() {
			var body struct {
				MsgSeq int64 `json:"msg_seq"`
			}
			if err := json.Unmarshal([]byte(call.Body), &body); err != nil {
				t.Fatal(err)
			}
			seqs = append(seqs, body.MsgSeq)
		}
		slices.Sort(seqs)
		var want []int64
		for seq := range int64(n) {
			want = append(want, seq+1)
		}
		if !slices.Equal(seqs, want) {
			t.Fatalf("msg_seq of the replies = %v, want 1 to %d, each once", seqs, n)
		}
	})
}

func TestMediaIsUploadedFirst(t *testing.T) {
	const url = "https://example.com/a.png"
	tests := []struct {
		name  string
		p     *event.Payload
		send  func(*Ctx, *message.Message) (api.SentMessage, error)
		scope string // 上传和发送的接口路径的前缀
		ref   string // 被动回复用的消息 ID 或事件 ID，以及 msg_seq
	}{
		{"reply in group", groupMsg("1", "m1", "pic"), (*Ctx).ReplyMessage, "/v2/groups/g1", `,"msg_id":"msg-1","msg_seq":1`},
		{"reply in c2c", c2cMsg("1", "u1", "pic"), (*Ctx).ReplyMessage, "/v2/users/u1", `,"msg_id":"msg-1","msg_seq":1`},
		{"active message", groupMsg("1", "m1", "pic"), (*Ctx).SendProactive, "/v2/groups/g1", ""},
		{"active message from the bot", groupMsg("1", "m1", "pic"), func(c *Ctx, m *message.Message) (api.SentMessage, error) {
			return c.bot.SendProactive(c, event.Chat{UserOpenID: "u2"}, m)
		}, "/v2/users/u2", ""},
		{"reply from the bot", groupMsg("1", "m1", "pic"), func(c *Ctx, m *message.Message) (api.SentMessage, error) {
			return c.bot.ReplyMessage(c, event.Chat{UserOpenID: "u2"}, "msg-9", 7, m)
		}, "/v2/users/u2", `,"msg_id":"msg-9","msg_seq":7`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, f := newTestBot()
				msg := message.Image(url)
				var errs recorder[error]
				b.OnCommand("pic").Handle(func(c *Ctx) error {
					_, err := tt.send(c, msg)
					errs.add(err)
					return nil
				})
				runOne(t, b, tt.p)
				noErrors(t, &errs)
				checkCalls(t, f, []apiCall{
					{"POST", tt.scope + "/files", `{"file_type":1,"url":"` + url + `","srv_send_msg":false}`},
					{"POST", tt.scope + "/messages", `{"msg_type":7,"media":{"file_info":"info-1"}` + tt.ref + `}`},
				})
				if !reflect.DeepEqual(msg, message.Image(url)) {
					t.Fatalf("the caller's media became %+v, want it unchanged", *msg.Media)
				}
			})
		})
	}
}

// 事件处理函数之外的被动回复使用调用方给的序号，并记入原消息的 TriggeredMessages，“正在输入”不记录。
func TestBotReplyMessageOutsideTheHandler(t *testing.T) {
	b, f := newTestBot(WithTriggeredMessages())
	ctx := t.Context()
	group := event.Chat{GroupOpenID: "g1"}
	sent, err := b.ReplyMessage(ctx, group, "msg-1", 5, message.Text("answer"))
	if err != nil || sent.ID != "sent-1" {
		t.Fatalf("ReplyMessage = %+v, %v, want sent-1", sent, err)
	}
	if _, err := b.ReplyMessage(ctx, group, "msg-1", 6, message.Typing(5*time.Second)); err != nil {
		t.Fatalf("ReplyMessage(typing) = %v", err)
	}
	calls := f.recorded()
	if len(calls) != 2 || calls[0] != (apiCall{"POST", "/v2/groups/g1/messages", `{"msg_type":0,"content":"answer","msg_id":"msg-1","msg_seq":5}`}) ||
		!strings.Contains(calls[1].Body, `"msg_id":"msg-1","msg_seq":6`) {
		t.Fatalf("API calls = %+v, want the answer with msg_seq 5 and typing with msg_seq 6", calls)
	}
	triggered, err := b.TriggeredMessages(ctx, "msg-1")
	if err != nil || len(triggered) != 1 || triggered[0].ID != "sent-1" {
		t.Fatalf("TriggeredMessages = %+v, %v, want only sent-1", triggered, err)
	}
}

func TestBotReplyMessageRejectsBadArguments(t *testing.T) {
	b, f := newTestBot()
	group := event.Chat{GroupOpenID: "g1"}
	for _, tc := range []struct {
		name  string
		to    event.Chat
		msgID string
		seq   int64
		m     *message.Message
		want  error // 为 nil 时只要求返回错误
	}{
		{"no chat", event.Chat{}, "msg-1", 1, message.Text("a"), ErrNoChat},
		// 没有 msg_id 的请求会被平台当作主动消息。
		{"no msg id", group, "", 1, message.Text("a"), ErrNotReplyable},
		{"negative seq", group, "msg-1", -1, message.Text("a"), nil},
		{"invalid message", group, "msg-1", 1, message.Text(""), message.ErrInvalid},
	} {
		if _, err := b.ReplyMessage(t.Context(), tc.to, tc.msgID, tc.seq, tc.m); err == nil || tc.want != nil && !errors.Is(err, tc.want) {
			t.Errorf("%s: ReplyMessage error = %v, want %v", tc.name, err, tc.want)
		}
	}
	checkCalls(t, f, nil)
}

// 发送前校验没通过的消息没有发出去，api.Rejected 要认得出来，调用方才能放心改用别的发法。
func TestInvalidMessagesAreRejected(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, f := newTestBot()
		empty := message.Text("")
		type result struct {
			name string
			err  error
		}
		var results recorder[result]
		b.OnCommand("ask").Handle(func(c *Ctx) error {
			_, err := c.ReplyMessage(empty)
			results.add(result{"Ctx.ReplyMessage", err})
			return nil
		})
		runOne(t, b, groupMsg("1", "m1", "ask"))
		ctx, group := t.Context(), event.Chat{GroupOpenID: "g1"}
		_, err := b.ReplyMessage(ctx, group, "msg-1", 1, empty)
		results.add(result{"Bot.ReplyMessage", err})
		_, err = b.SendProactive(ctx, group, empty)
		results.add(result{"Bot.SendProactive", err})
		_, err = b.Upload(ctx, group, empty)
		results.add(result{"Bot.Upload", err})
		for _, r := range results.all() {
			if !errors.Is(r.err, message.ErrInvalid) || !api.Rejected(r.err) {
				t.Errorf("%s error = %v, Rejected = %v, want an invalid message error that Rejected reports", r.name, r.err, api.Rejected(r.err))
			}
		}
		if n := len(results.all()); n != 4 {
			t.Errorf("got %d results, want 4", n)
		}
		checkCalls(t, f, nil)
	})
}

// 网络错误后重试沿用同一个序号，平台据此识别出重复的请求。
func TestBotReplyMessageRetriesWithTheSameSeq(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, f := newTestBot()
		var failed atomic.Bool
		f.hook = func(_ context.Context, call apiCall) error {
			if strings.HasSuffix(call.Path, "/messages") && failed.CompareAndSwap(false, true) {
				return errors.New("connection reset by peer")
			}
			return nil
		}
		if _, err := b.ReplyMessage(t.Context(), event.Chat{UserOpenID: "u1"}, "msg-1", 3, message.Text("a")); err != nil {
			t.Fatalf("ReplyMessage = %v, want nil after a retry", err)
		}
		attempt := apiCall{"POST", "/v2/users/u1/messages", `{"msg_type":0,"content":"a","msg_id":"msg-1","msg_seq":3}`}
		checkCalls(t, f, []apiCall{attempt, attempt})
	})
}

func TestSentMessagesListsRepliesInOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := newTestBot()
		var errs recorder[error]
		var sent recorder[[]api.SentMessage]
		b.OnCommand("ask").Handle(func(c *Ctx) error {
			errs.add(c.Reply("a"))
			_, err := c.ReplyMessage(message.Typing(5 * time.Second))
			errs.add(err)
			_, err = c.ReplyMessage(message.Text("b"))
			errs.add(err)
			_, err = c.SendProactive(message.Typing(5 * time.Second))
			errs.add(err)
			_, err = c.SendProactive(message.Text("c"))
			errs.add(err)
			s, err := c.Stream(api.StreamText)
			if err == nil {
				err = s.Write(c, "d")
			}
			if err == nil {
				_, err = s.Finish(c)
			}
			errs.add(err)
			sent.add(c.SentMessages())
			return nil
		})
		runOne(t, b, c2cMsg("1", "u1", "ask"))
		noErrors(t, &errs)
		got := sent.all()
		if len(got) != 1 {
			t.Fatalf("the handler ran %d times, want once", len(got))
		}
		var ids []string
		for _, m := range got[0] {
			ids = append(ids, m.ID)
		}
		if want := []string{"sent-1", "sent-3", "sent-5", "stream-1"}; !slices.Equal(ids, want) {
			t.Fatalf("SentMessages IDs = %v, want %v", ids, want)
		}
	})
}

func TestInteractionIsRespondedAutomatically(t *testing.T) {
	succeeded := []apiCall{{"PUT", "/interactions/it-1", `{"code":0}`}}
	failed := []apiCall{{"PUT", "/interactions/it-1", `{"code":1}`}}
	tests := []struct {
		name    string
		kind    event.InteractionKind
		handler Handler
		want    []apiCall
	}{
		{"button, handler succeeds", event.InteractionButton, noop, succeeded},
		{"button, handler fails", event.InteractionButton, func(*Ctx) error { return errors.New("boom") }, failed},
		{"button, the only route skips", event.InteractionButton, func(*Ctx) error { return SkipRoute }, succeeded},
		{"feedback", event.InteractionFeedback, noop, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, f := newTestBot()
				On[event.Event](b).Handle(func(c *Ctx, _ event.Event) error { return tt.handler(c) })
				runOne(t, b, groupInteraction("1", tt.kind))
				checkCalls(t, f, tt.want)
			})
		})
	}
}

func TestInteractionIsRespondedAfterTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, f := newTestBot(WithHandlerTimeout(time.Second))
		var mu sync.Mutex
		ctxErrs := make(map[string]error)
		f.hook = func(ctx context.Context, call apiCall) error {
			mu.Lock()
			defer mu.Unlock()
			ctxErrs[call.Method+" "+call.Path] = ctx.Err()
			return nil
		}
		On[event.Event](b).Handle(func(c *Ctx, _ event.Event) error {
			<-c.Done()
			return nil
		})
		runOne(t, b, groupInteraction("1", event.InteractionButton))
		checkCalls(t, f, []apiCall{{"PUT", "/interactions/it-1", `{"code":0}`}})
		mu.Lock()
		defer mu.Unlock()
		if err, ok := ctxErrs["PUT /interactions/it-1"]; !ok || err != nil {
			t.Fatalf("ctx error of the response request = %v (sent: %v), want nil", err, ok)
		}
	})
}

func TestManualRespond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, f := newTestBot()
		var errs recorder[error]
		On[event.Event](b).Handle(func(c *Ctx, _ event.Event) error {
			errs.add(c.RespondInteraction(api.InteractionDuplicate))
			errs.add(c.RespondInteraction(api.InteractionOK))
			return nil
		})
		runOne(t, b, groupInteraction("1", event.InteractionButton))
		got := errs.all()
		if len(got) != 2 || got[0] != nil || !errors.Is(got[1], ErrAlreadyResponded) {
			t.Fatalf("RespondInteraction errors = %v, want nil then ErrAlreadyResponded", got)
		}
		checkCalls(t, f, []apiCall{{"PUT", "/interactions/it-1", `{"code":3}`}})
	})
}

type probeKey struct{}

type ctxProbe struct {
	next http.RoundTripper
	seen recorder[any]
	errs recorder[error]
}

func (p *ctxProbe) RoundTrip(r *http.Request) (*http.Response, error) {
	p.seen.add(r.Context().Value(probeKey{}))
	p.errs.add(r.Context().Err())
	return p.next.RoundTrip(r)
}

func traceMiddleware(next Handler) Handler {
	return func(c *Ctx) error {
		return next(c.WithContext(context.WithValue(c, probeKey{}, "traced")))
	}
}

func TestRespondOnDerivedCtxCarriesItsValuesPastTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		probe := &ctxProbe{next: &fakeAPI{}}
		b, _ := newTestBot(WithHTTPClient(&http.Client{Transport: probe}), WithHandlerTimeout(time.Second))
		b.Use(traceMiddleware)
		var errs recorder[error]
		On[event.Event](b).Handle(func(c *Ctx, _ event.Event) error {
			<-c.Done()
			errs.add(c.RespondInteraction(api.InteractionOK))
			return nil
		})
		runOne(t, b, groupInteraction("1", event.InteractionButton))
		if got := errs.all(); len(got) != 1 || got[0] != nil {
			t.Fatalf("RespondInteraction after the deadline = %v, want nil", got)
		}
		if got := probe.seen.all(); !slices.Equal(got, []any{nil, "traced"}) {
			t.Fatalf("ctx values seen by the API requests = %v, want [<nil> traced]", got)
		}
		if got := probe.errs.all(); !slices.Equal(got, []error{nil, nil}) {
			t.Fatalf("ctx errors seen by the API requests = %v, want [<nil> <nil>]", got)
		}
	})
}

func TestUploadedMediaIsSentAgainWithoutUploading(t *testing.T) {
	b, f := newTestBot()
	ctx := t.Context()
	to := event.Chat{GroupOpenID: "g1"}
	msg := message.Image("https://example.com/a.png")
	uploaded, err := b.Upload(ctx, to, msg)
	if err != nil || uploaded.Media == nil || uploaded.Media.FileInfo != "info-1" {
		t.Fatalf("Upload = %+v, %v, want the media with file_info info-1", uploaded, err)
	}
	if !reflect.DeepEqual(msg, message.Image("https://example.com/a.png")) {
		t.Fatalf("the caller's media became %+v, want it unchanged", *msg.Media)
	}
	if _, err := b.ReplyMessage(ctx, to, "msg-1", 1, uploaded); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SendProactive(ctx, to, uploaded); err != nil {
		t.Fatal(err)
	}
	checkCalls(t, f, []apiCall{
		{"POST", "/v2/groups/g1/files", `{"file_type":1,"url":"https://example.com/a.png","srv_send_msg":false}`},
		{"POST", "/v2/groups/g1/messages", `{"msg_type":7,"media":{"file_info":"info-1"},"msg_id":"msg-1","msg_seq":1}`},
		{"POST", "/v2/groups/g1/messages", `{"msg_type":7,"media":{"file_info":"info-1"}}`},
	})
}
