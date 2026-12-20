package flow_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/flow"
	"github.com/DiheMoe/ZerinoBot/store"
	"github.com/DiheMoe/ZerinoBot/zerinotest"
)

func TestConversation(t *testing.T) {
	var trace recorder[string]
	s := &faultStore{Store: store.NewMemory()}
	h := zerinotest.New(t, routes(t, flow.NewEngine(), register(&trace), &trace), zerino.WithStore(s))
	for _, text := range []string{"注册", "张三", "abc", "18"} {
		h.GroupAtMessage("g1", "m1", text)
	}
	equal(t, "replies", h.Texts(), []string{"你叫什么？", "几岁？", "请输入数字", "张三，18 岁，注册成功"})
	reads := s.reads.Load()
	h.GroupAtMessage("g1", "m1", "你好")
	equal(t, "trace", trace.all(), []string{"routed 你好"})
	if n := s.reads.Load() - reads; n != 1 {
		t.Errorf("the engine read the state %d times for a message without a conversation, want 1", n)
	}
}

func TestEarlyExit(t *testing.T) {
	errExit := errors.New("exit failed")
	tests := []struct {
		name    string
		opts    []flow.Option
		texts   []string      // 依次发送的消息，最后一条让对话结束
		sleep   time.Duration // 发最后一条消息之前等多久
		exitErr error         // OnExit 设置的函数返回的错误
		exit    string        // OnExit 设置的函数记下的内容
		routed  bool          // 让对话结束的那条消息是否也交给路由
	}{
		{name: "idle timeout", opts: []flow.Option{flow.WithIdleTimeout(time.Minute)}, texts: []string{"注册", "张三", "李四"},
			sleep: time.Minute + time.Second, exit: "exit idle_timeout 张三 1", routed: true},
		{name: "idle timeout with OnExit error", opts: []flow.Option{flow.WithIdleTimeout(time.Minute)}, texts: []string{"注册", "张三", "李四"},
			sleep: time.Minute + time.Second, exitErr: errExit, exit: "exit idle_timeout 张三 1"},
		{name: "too many retries", opts: []flow.Option{flow.WithMaxRetriesPerStep(1)}, texts: []string{"注册", "张三", "李四"},
			exit: "exit too_many_retries 李四 2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var trace recorder[string]
				attempts := flow.New[profile]("attempts", tt.opts...).
					Step(func(*zerino.Ctx, *profile) (flow.Action, error) { return flow.Next, nil }).
					Step(func(c *zerino.Ctx, p *profile) (flow.Action, error) {
						p.Name = c.Text()
						p.Age++
						return flow.Retry, nil
					})
				attempts.OnExit(func(_ *zerino.Ctx, p *profile, r flow.ExitReason) error {
					trace.add(fmt.Sprintf("exit %s %s %d", r, p.Name, p.Age))
					return tt.exitErr
				})
				want := []string{tt.exit}
				h := zerinotest.New(t, routes(t, flow.NewEngine(), attempts, &trace))
				last := len(tt.texts) - 1
				for _, text := range tt.texts[:last] {
					h.GroupAtMessage("g1", "m1", text)
				}
				time.Sleep(tt.sleep)
				h.GroupAtMessage("g1", "m1", tt.texts[last])
				h.GroupAtMessage("g1", "m1", "你好")
				if tt.routed {
					want = append(want, "routed "+tt.texts[last])
				}
				equal(t, "trace", trace.all(), append(want, "routed 你好"))
				if tt.exitErr != nil {
					oneError(t, h, tt.exitErr)
				}
			})
		})
	}
}

func TestPanickingStepEndsConversation(t *testing.T) {
	var trace recorder[string]
	f := flow.New[struct{}]("fail").
		Step(func(*zerino.Ctx, *struct{}) (flow.Action, error) { return flow.Next, nil }).
		Step(func(*zerino.Ctx, *struct{}) (flow.Action, error) { panic("boom") })
	h := zerinotest.New(t, routes(t, flow.NewEngine(), f, &trace))
	for _, text := range []string{"注册", "张三", "李四"} {
		h.GroupAtMessage("g1", "m1", text)
	}
	oneError(t, h, zerino.ErrPanic)
	equal(t, "trace", trace.all(), []string{"routed 李四"})
}

func TestCorruptStateIsDeleted(t *testing.T) {
	s := store.NewMemory()
	var trace recorder[string]
	h := zerinotest.New(t, routes(t, flow.NewEngine(), register(&trace), &trace), zerino.WithStore(s))
	if err := s.Set(t.Context(), stateKey(h), []byte("{"), 0); err != nil {
		t.Fatal(err)
	}
	h.GroupAtMessage("g1", "m1", "张三")
	equal(t, "trace", trace.all(), []string{"routed 张三"})
	if _, err := s.Get(t.Context(), stateKey(h)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get(%q) error = %v, want store.ErrNotFound", stateKey(h), err)
	}
}

type ctxStore struct{ store.Store }

func (s ctxStore) CompareAndSwap(ctx context.Context, key string, oldVal, newVal []byte, ttl time.Duration) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return s.Store.CompareAndSwap(ctx, key, oldVal, newVal, ttl)
}

var (
	errLostReply  = errors.New("reply lost")
	errReadFailed = errors.New("read failed")
)

type fault func(ctx context.Context, write func() error) error

type faultStore struct {
	store.Store
	faults  map[int64]fault
	readErr error
	writes  atomic.Int64
	reads   atomic.Int64
}

func (s *faultStore) Get(ctx context.Context, key string) ([]byte, error) {
	if !strings.Contains(key, ":flow:") {
		return s.Store.Get(ctx, key)
	}
	s.reads.Add(1)
	if s.readErr != nil {
		return nil, s.readErr
	}
	return s.Store.Get(ctx, key)
}

func (s *faultStore) Set(ctx context.Context, key string, val []byte, ttl time.Duration) error {
	return s.write(ctx, key, func() error { return s.Store.Set(ctx, key, val, ttl) })
}

func (s *faultStore) CompareAndSwap(ctx context.Context, key string, oldVal, newVal []byte, ttl time.Duration) (bool, error) {
	var ok bool
	err := s.write(ctx, key, func() (err error) {
		ok, err = s.Store.CompareAndSwap(ctx, key, oldVal, newVal, ttl)
		return err
	})
	if err != nil {
		return false, err
	}
	return ok, nil
}

func (s *faultStore) write(ctx context.Context, key string, do func() error) error {
	if strings.Contains(key, ":flow:") {
		if f := s.faults[s.writes.Add(1)]; f != nil {
			return f(ctx, do)
		}
	}
	return do()
}

func loseReply(_ context.Context, write func() error) error {
	if err := write(); err != nil {
		return err
	}
	return errLostReply
}

func landLate(ctx context.Context, write func() error) error {
	<-ctx.Done()
	if err := write(); err != nil {
		return err
	}
	return ctx.Err()
}

func TestLostWriteReply(t *testing.T) {
	tests := []struct {
		name    string
		lose    int64 // 第几次写入对话状态时丢失回复
		texts   []string
		replies []string
		trace   []string
		kept    bool // 最后 Store 里是否还有对话状态
	}{
		{name: "start", lose: 1, texts: []string{"注册", "张三"}, trace: []string{"routed 张三"}},
		{name: "commit", lose: 2, texts: []string{"注册", "张三"}, replies: []string{"你叫什么？", "几岁？"}, kept: true},
		{name: "delete", lose: 3, texts: []string{"注册", "取消", "张三"}, replies: []string{"你叫什么？"}, trace: []string{"routed 张三"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &faultStore{Store: store.NewMemory(), faults: map[int64]fault{tt.lose: loseReply}}
			var trace recorder[string]
			h := zerinotest.New(t, routes(t, flow.NewEngine(), register(&trace, flow.WithCancelOn("取消")), &trace), zerino.WithStore(s))
			h.GroupAtMessage("g1", "m1", tt.texts[0])
			if tt.name == "start" {
				if _, err := s.Get(t.Context(), stateKey(h)); !errors.Is(err, store.ErrNotFound) {
					t.Fatalf("after the failed start, Get(%q) error = %v, want store.ErrNotFound", stateKey(h), err)
				}
			}
			for _, text := range tt.texts[1:] {
				h.GroupAtMessage("g1", "m1", text)
			}
			equal(t, "replies", h.Texts(), tt.replies)
			equal(t, "trace", trace.all(), tt.trace)
			oneError(t, h, errLostReply)
			if _, err := s.Get(t.Context(), stateKey(h)); (err == nil) != tt.kept {
				t.Fatalf("Get(%q) error = %v, want a state: %v", stateKey(h), err, tt.kept)
			}
		})
	}
}

func TestUndoKeepsOtherInstancesState(t *testing.T) {
	mem := store.NewMemory()
	other := []byte(`{"name":"steps","step":2,"retries":0,"deadline":"2100-01-01T00:00:00Z","data":{}}`)
	var key string // 对话状态的 key，创建 Harness 之后才知道
	takeOver := func(ctx context.Context, write func() error) error {
		if err := write(); err != nil {
			return err
		}
		if err := mem.Set(ctx, key, other, time.Hour); err != nil {
			return err
		}
		return errLostReply
	}
	s := &faultStore{Store: mem, faults: map[int64]fault{3: takeOver}}
	var trace recorder[string]
	h := zerinotest.New(t, routes(t, flow.NewEngine(), steps(&trace, nil), &trace), zerino.WithStore(s))
	key = stateKey(h)
	for _, text := range []string{"注册", "张三"} {
		h.GroupAtMessage("g1", "m1", text)
	}
	if got, err := mem.Get(t.Context(), key); err != nil || !bytes.Equal(got, other) {
		t.Fatalf("state = %s, %v, want the state written by the other instance", got, err)
	}
	oneError(t, h, errLostReply)
}

func TestReadErrorReachesOnError(t *testing.T) {
	s := &faultStore{Store: store.NewMemory(), readErr: errReadFailed}
	var trace recorder[string]
	h := zerinotest.New(t, routes(t, flow.NewEngine(), register(&trace), &trace), zerino.WithStore(s))
	h.GroupAtMessage("g1", "m1", "你好")
	equal(t, "trace", trace.all(), nil)
	oneError(t, h, errReadFailed)
}

func TestStepSeesHowManyTimesItReturnedRetry(t *testing.T) {
	var trace recorder[string]
	f := flow.New[struct{}]("quiz", flow.WithMaxRetriesPerStep(2)).
		Step(func(*zerino.Ctx, *struct{}) (flow.Action, error) { return flow.Next, nil }).
		Step(func(c *zerino.Ctx, _ *struct{}) (flow.Action, error) {
			n := flow.Retries(c)
			trace.add("step 1 retries " + strconv.Itoa(n) + " " + c.Text())
			switch {
			case c.Text() == "ok":
				return flow.Next, nil
			case n == 2:
				return flow.End, c.Reply("错太多次了")
			}
			return flow.Retry, c.Reply("再试一次")
		}).
		Step(func(c *zerino.Ctx, _ *struct{}) (flow.Action, error) {
			trace.add("step 2 retries " + strconv.Itoa(flow.Retries(c)))
			return flow.End, nil
		})
	h := zerinotest.New(t, routes(t, flow.NewEngine(), f, &trace))
	for _, text := range []string{"注册", "x", "ok", "y"} {
		h.GroupAtMessage("g1", "m1", text)
	}
	for _, text := range []string{"注册", "x", "x", "x", "after"} {
		h.GroupAtMessage("g1", "m2", text)
	}
	equal(t, "trace", trace.all(), []string{
		"step 1 retries 0 x", "step 1 retries 1 ok", "step 2 retries 0",
		"step 1 retries 0 x", "step 1 retries 1 x", "step 1 retries 2 x", "routed after",
	})
	equal(t, "replies", h.Texts(), []string{"再试一次", "再试一次", "再试一次", "错太多次了"})
}
