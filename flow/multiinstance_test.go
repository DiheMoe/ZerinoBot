package flow_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/flow"
	"github.com/DiheMoe/ZerinoBot/store"
	"github.com/DiheMoe/ZerinoBot/zerinotest"
)

func slowRegister(release <-chan struct{}) *flow.Flow[profile] {
	return flow.New[profile]("register").
		Step(func(c *zerino.Ctx, _ *profile) (flow.Action, error) {
			return flow.Next, c.Reply("你叫什么？")
		}).
		Step(func(c *zerino.Ctx, s *profile) (flow.Action, error) {
			s.Name = c.Text()
			if s.Name == "张三" {
				<-release
			}
			return flow.Next, c.Reply("几岁？")
		}).
		Step(func(c *zerino.Ctx, s *profile) (flow.Action, error) {
			return flow.End, c.Reply(s.Name + "，" + c.Text() + " 岁")
		})
}

func TestSecondInstanceWaitsForRunningStep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := store.NewMemory()
		var trace recorder[string]
		release, unblock := pause()
		defer unblock()
		f := slowRegister(release)
		h1 := zerinotest.New(t, routes(t, flow.NewEngine(), f, &trace), zerino.WithStore(s))
		h2 := zerinotest.New(t, routes(t, flow.NewEngine(), f, &trace), zerino.WithStore(s))
		h1.GroupAtMessage("g1", "m1", "注册")
		h1.Push(atBot("m1", "张三"))
		synctest.Wait()
		h2.Push(atBot("m1", "18"))
		time.Sleep(time.Second)
		synctest.Wait()
		equal(t, "h2 replies while h1 runs the step", h2.Texts(), nil)

		unblock()
		time.Sleep(time.Second)
		synctest.Wait()
		equal(t, "h1 replies", h1.Texts(), []string{"你叫什么？", "几岁？"})
		equal(t, "h2 replies", h2.Texts(), []string{"张三，18 岁"})
		equal(t, "trace", trace.all(), nil)
	})
}

func TestExpiredLeaseIsTakenOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := store.NewMemory()
		var trace recorder[string]
		release, unblock := pause()
		defer unblock()
		f := slowRegister(release)
		h1 := zerinotest.New(t, routes(t, flow.NewEngine(), f, &trace),
			zerino.WithStore(s), zerino.WithHandlerTimeout(10*time.Second))
		h2 := zerinotest.New(t, routes(t, flow.NewEngine(), f, &trace), zerino.WithStore(s))
		h1.GroupAtMessage("g1", "m1", "注册")
		h1.Push(atBot("m1", "张三"))
		synctest.Wait()
		time.Sleep(11 * time.Second)
		h2.GroupAtMessage("g1", "m1", "李四")
		h2.GroupAtMessage("g1", "m1", "18")
		equal(t, "h2 replies", h2.Texts(), []string{"几岁？", "李四，18 岁"})

		unblock()
		synctest.Wait()
		// h1 卡住的步骤已超过截止时间，恢复后的回复因 ctx 已结束而失败。
		oneError(t, h1, context.DeadlineExceeded)
		h2.GroupAtMessage("g1", "m1", "你好")
		equal(t, "trace", trace.all(), []string{"routed 你好"})
	})
}

func TestNoTimeoutStepCanceledWhenLeaseEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := store.NewMemory()
		var trace recorder[string]
		f := flow.New[struct{}]("wait").Step(func(c *zerino.Ctx, _ *struct{}) (flow.Action, error) {
			trace.add("step 0 " + c.Text())
			<-c.Done()
			return flow.Next, c.Err()
		})
		setup := func(b *zerino.Bot) {
			flows := flow.NewEngine()
			install(t, b, flows)
			b.OnCommand("go").NoTimeout().Handle(flow.StartHandler(flows, f))
		}
		h1 := zerinotest.New(t, setup, zerino.WithStore(s))
		h2 := zerinotest.New(t, setup, zerino.WithStore(s))
		h1.Push(atBot("m1", "go"))
		time.Sleep(time.Minute + time.Second)
		synctest.Wait()
		h2.Push(atBot("m1", "张三"))
		synctest.Wait()
		equal(t, "trace", trace.all(), []string{"step 0 go"})
		oneError(t, h1, context.DeadlineExceeded)
	})
}

func TestStateOfCrashedStepExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := store.NewMemory()
		var trace recorder[string]
		release, unblock := pause()
		defer unblock()
		h := zerinotest.New(t, routes(t, flow.NewEngine(), slowRegister(release), &trace),
			zerino.WithStore(s), zerino.WithHandlerTimeout(time.Hour))
		h.GroupAtMessage("g1", "m1", "注册")
		h.Push(atBot("m1", "张三"))
		synctest.Wait()
		time.Sleep(time.Hour + 10*time.Minute - time.Second)
		if _, err := s.Get(t.Context(), stateKey(h)); err != nil {
			t.Fatalf("Get(%q) 1s before the state expires = %v, want the state", stateKey(h), err)
		}
		time.Sleep(time.Second)
		if _, err := s.Get(t.Context(), stateKey(h)); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("Get(%q) 10 minutes after the lease ended = %v, want store.ErrNotFound", stateKey(h), err)
		}
		// 卡住的步骤早已超过截止时间，恢复后的回复因 ctx 已结束而失败。
		unblock()
		synctest.Wait()
		oneError(t, h, context.DeadlineExceeded)
	})
}

type gateStore struct {
	store.Store
	mu      sync.Mutex
	waiting int
	open    chan struct{}
}

// 需在 synctest bubble 内调用，否则新建的 channel 归属不同 bubble。
func (s *gateStore) hold(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.waiting, s.open = n, make(chan struct{})
}

func (s *gateStore) CompareAndSwap(ctx context.Context, key string, oldVal, newVal []byte, ttl time.Duration) (bool, error) {
	if strings.Contains(key, ":flow:") {
		s.wait(ctx)
	}
	return s.Store.CompareAndSwap(ctx, key, oldVal, newVal, ttl)
}

func (s *gateStore) wait(ctx context.Context) {
	s.mu.Lock()
	if s.waiting == 0 {
		s.mu.Unlock()
		return
	}
	s.waiting--
	if s.waiting == 0 {
		close(s.open)
	}
	open := s.open
	s.mu.Unlock()
	select {
	case <-open:
	case <-ctx.Done():
	}
}

func TestConcurrentMessagesRunEachStepOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &gateStore{Store: store.NewMemory()}
		var trace recorder[string]
		f := steps(&trace, nil)
		h1 := zerinotest.New(t, routes(t, flow.NewEngine(), f, &trace), zerino.WithStore(s))
		h2 := zerinotest.New(t, routes(t, flow.NewEngine(), f, &trace), zerino.WithStore(s))
		h1.GroupAtMessage("g1", "m1", "注册")
		s.hold(2)
		h1.Push(atBot("m1", "张三"))
		h2.Push(atBot("m1", "李四"))
		time.Sleep(time.Second)
		synctest.Wait()
		got := trace.all()
		if !slices.Equal(got, []string{"step 0 注册", "step 1 张三", "step 2 李四"}) &&
			!slices.Equal(got, []string{"step 0 注册", "step 1 李四", "step 2 张三"}) {
			t.Fatalf("trace = %q, want step 1 and step 2 to run once each, one per message", got)
		}
	})
}

func TestConcurrentCancelExitsOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &gateStore{Store: store.NewMemory()}
		var trace recorder[string]
		f := steps(&trace, nil, flow.WithCancelOn("取消"))
		h1 := zerinotest.New(t, routes(t, flow.NewEngine(), f, &trace), zerino.WithStore(s))
		h2 := zerinotest.New(t, routes(t, flow.NewEngine(), f, &trace), zerino.WithStore(s))
		h1.GroupAtMessage("g1", "m1", "注册")
		s.hold(2)
		h1.Push(atBot("m1", "取消"))
		h2.Push(atBot("m1", "取消"))
		synctest.Wait()
		got := trace.all()
		slices.Sort(got)
		equal(t, "trace", got, []string{"exit canceled", "routed 取消", "step 0 注册"})
	})
}

func TestMessageWaitingForLastStepRoutesOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := store.NewMemory()
		var trace recorder[string]
		release, unblock := pause()
		defer unblock()
		once := flow.New[struct{}]("once").Step(func(*zerino.Ctx, *struct{}) (flow.Action, error) {
			<-release
			return flow.End, nil
		})
		h1 := zerinotest.New(t, routes(t, flow.NewEngine(), once, &trace), zerino.WithStore(s))
		h2 := zerinotest.New(t, routes(t, flow.NewEngine(), once, &trace), zerino.WithStore(s))
		h1.Push(atBot("m1", "注册"))
		synctest.Wait()
		h2.Push(atBot("m1", "菜单"))
		time.Sleep(time.Second)
		synctest.Wait()
		equal(t, "trace while h1 runs the last step", trace.all(), nil)

		unblock()
		time.Sleep(time.Second)
		synctest.Wait()
		equal(t, "trace", trace.all(), []string{"routed 菜单"})
	})
}

func TestCanceledEventReleasesLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := ctxStore{&faultStore{Store: store.NewMemory(), faults: map[int64]fault{3: landLate}}}
		var trace recorder[string]
		f := steps(&trace, nil)
		h1 := zerinotest.New(t, routes(t, flow.NewEngine(), f, &trace), zerino.WithStore(s))
		h2 := zerinotest.New(t, routes(t, flow.NewEngine(), f, &trace), zerino.WithStore(s))
		h1.GroupAtMessage("g1", "m1", "注册")
		h1.Push(atBot("m1", "张三"))
		synctest.Wait()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := h1.Bot().Shutdown(ctx); err != nil {
			t.Fatal(err)
		}
		h2.GroupAtMessage("g1", "m1", "李四")
		equal(t, "trace", trace.all(), []string{"step 0 注册", "step 1 李四"})
		oneError(t, h1, context.Canceled)
	})
}

func TestNewerReleaseLeaseIsNotAwaited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := store.NewMemory()
		var trace recorder[string]
		release, unblock := pause()
		defer unblock()
		updated := zerinotest.New(t, routes(t, flow.NewEngine(), steps(&trace, release), &trace), zerino.WithStore(s))
		old := zerinotest.New(t, routes(t, flow.NewEngine(), register(&trace), &trace), zerino.WithStore(s))
		updated.Push(atBot("m1", "注册"))
		synctest.Wait()
		old.Push(atBot("m1", "张三"))
		synctest.Wait()
		equal(t, "trace", trace.all(), []string{"step 0 注册", "routed 张三"})

		unblock()
		synctest.Wait()
		updated.GroupAtMessage("g1", "m1", "李四")
		equal(t, "trace", trace.all(), []string{"step 0 注册", "routed 张三", "step 1 李四"})
	})
}

func TestWaitForLeaseGivesUp(t *testing.T) {
	noDeadline := func(next zerino.Handler) zerino.Handler {
		return func(c *zerino.Ctx) error { return next(c.WithContext(context.WithoutCancel(c))) }
	}
	type report struct {
		err error
		at  time.Time
	}
	synctest.Test(t, func(t *testing.T) {
		s := store.NewMemory()
		var trace recorder[string]
		var reported recorder[report]
		release, unblock := pause()
		defer unblock()
		f := steps(&trace, release)
		h1 := zerinotest.New(t, func(b *zerino.Bot) {
			b.Use(noDeadline)
			routes(t, flow.NewEngine(), f, &trace)(b)
		}, zerino.WithStore(s))
		onError := zerino.WithOnError(func(_ *zerino.Ctx, err error) { reported.add(report{err, time.Now()}) })
		h2 := zerinotest.New(t, routes(t, flow.NewEngine(), f, &trace), zerino.WithStore(s), onError)
		h1.Push(atBot("m1", "注册"))
		synctest.Wait()
		start := time.Now()
		h2.Push(atBot("m1", "张三"))
		time.Sleep(4 * time.Second)
		synctest.Wait()
		got := reported.all()
		if len(got) != 1 || !errors.Is(got[0].err, flow.ErrBusy) || got[0].at.Sub(start) != 3*time.Second {
			var desc []string
			for _, r := range got {
				desc = append(desc, fmt.Sprintf("%v after %v", r.err, r.at.Sub(start)))
			}
			t.Fatalf("h2 reported %q, want one error wrapping %v %v after the message arrived", desc, flow.ErrBusy, 3*time.Second)
		}
		oneError(t, h2, flow.ErrBusy)
		equal(t, "trace", trace.all(), []string{"step 0 注册"})
	})
}
