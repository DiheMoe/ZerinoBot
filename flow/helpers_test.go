package flow_test

import (
	"errors"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"go.uber.org/goleak"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/flow"
	"github.com/DiheMoe/ZerinoBot/zerinotest"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

type recorder[T any] struct {
	mu   sync.Mutex
	list []T
}

func (r *recorder[T]) add(v T) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.list = append(r.list, v)
}

func (r *recorder[T]) all() []T {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.list)
}

func equal(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s = %q, want %q", what, got, want)
	}
}

func oneError(t *testing.T, h *zerinotest.Harness, targets ...error) {
	t.Helper()
	errs := h.Errors()
	ok := len(errs) == 1
	for _, target := range targets {
		ok = ok && errors.Is(errs[0], target)
	}
	if !ok {
		t.Fatalf("reported %v, want one error wrapping %v", errs, targets)
	}
}

// 需 defer unblock，避免测试中途失败时 Bot 关停卡死。
func pause() (release <-chan struct{}, unblock func()) {
	ch := make(chan struct{})
	return ch, sync.OnceFunc(func() { close(ch) })
}

func routes[T any](t *testing.T, flows *flow.Engine, f *flow.Flow[T], trace *recorder[string]) func(b *zerino.Bot) {
	return func(b *zerino.Bot) {
		install(t, b, flows)
		b.OnCommand("注册").Handle(flow.StartHandler(flows, f))
		zerino.On[event.Event](b).Handle(func(c *zerino.Ctx, _ event.Event) error {
			trace.add("routed " + c.Text())
			return nil
		})
	}
}

func install(t *testing.T, b *zerino.Bot, flows *flow.Engine) {
	t.Helper()
	if err := b.Install(t.Context(), flows.Plugin()); err != nil {
		t.Fatal(err)
	}
}

type profile struct {
	Name string
	Age  int
}

func register(trace *recorder[string], opts ...flow.Option) *flow.Flow[profile] {
	return flow.New[profile]("register", opts...).
		Step(func(c *zerino.Ctx, _ *profile) (flow.Action, error) {
			return flow.Next, c.Reply("你叫什么？")
		}).
		Step(func(c *zerino.Ctx, s *profile) (flow.Action, error) {
			s.Name = c.Text()
			return flow.Next, c.Reply("几岁？")
		}).
		Step(func(c *zerino.Ctx, s *profile) (flow.Action, error) {
			age, err := strconv.Atoi(c.Text())
			if err != nil {
				return flow.Retry, c.Reply("请输入数字")
			}
			s.Age = age
			return flow.End, c.Reply(s.Name + "，" + strconv.Itoa(age) + " 岁，注册成功")
		}).
		OnExit(func(_ *zerino.Ctx, _ *profile, r flow.ExitReason) error {
			trace.add("exit " + r.String())
			return nil
		})
}

func steps(trace *recorder[string], release <-chan struct{}, opts ...flow.Option) *flow.Flow[struct{}] {
	f := flow.New[struct{}]("steps", opts...)
	for i := range 3 {
		f.Step(func(c *zerino.Ctx, _ *struct{}) (flow.Action, error) {
			trace.add("step " + strconv.Itoa(i) + " " + c.Text())
			if i == 0 && release != nil {
				<-release
			}
			return flow.Next, nil
		})
	}
	return f.OnExit(func(_ *zerino.Ctx, _ *struct{}, r flow.ExitReason) error {
		trace.add("exit " + r.String())
		return nil
	})
}

func stateKey(h *zerinotest.Harness) string {
	return "zerino:" + h.Bot().AppID() + ":flow:g:g1:m1"
}

var nextID atomic.Int64

func atBot(member, text string) *event.GroupAtMessage {
	return &event.GroupAtMessage{
		Message: event.Message{
			MsgID:   "msg-" + strconv.FormatInt(nextID.Add(1), 10),
			Author:  event.Author{MemberOpenID: member},
			Content: " " + text,
		},
		GroupOpenID: "g1",
	}
}
