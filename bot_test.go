package zerino

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"runtime"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/store"
)

func TestDispatchWhileStarting(t *testing.T) {
	b, _ := newTestBot()
	b.OnCommand("ping").Handle(noop)
	accepted := make(chan struct{})
	go func() {
		defer close(accepted)
		for i := 0; t.Context().Err() == nil; i++ {
			err := b.Dispatch(context.Background(), groupMsg(strconv.Itoa(i), "m1", "ping"))
			if err == nil {
				return
			}
			if !errors.Is(err, ErrNotRunning) {
				t.Errorf("Dispatch while starting = %v, want nil or ErrNotRunning", err)
				return
			}
		}
	}()
	start(t, b)
	await(t, accepted, "Dispatch accepting an event")
	stop(t, b)
}

func TestRegistrationRacingWithStart(t *testing.T) {
	b, _ := newTestBot()
	registering, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = recover() }()
		for i := 0; ; i++ {
			b.Use(func(next Handler) Handler { return next })
			if i == 0 {
				close(registering)
			}
		}
	}()
	<-registering
	start(t, b)
	await(t, done, "the registering goroutine")
	stop(t, b)
}

func TestShutdownAndStartWaitForARunningShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := newTestBot()
		release := make(chan struct{})
		var handlerDone atomic.Bool
		b.OnCommand("block").Handle(func(*Ctx) error {
			<-release
			handlerDone.Store(true)
			return nil
		})
		start(t, b)
		dispatch(t, b, groupMsg("1", "m1", "block"))
		synctest.Wait()
		first := make(chan error, 1)
		go func() { first <- b.Shutdown(t.Context()) }()
		synctest.Wait()
		second := make(chan error, 1)
		go func() { second <- b.Shutdown(t.Context()) }()
		started := make(chan error, 1)
		go func() { started <- b.Start(t.Context()) }()
		synctest.Wait()
		select {
		case err := <-second:
			t.Errorf("second Shutdown returned %v while the first was waiting for the handler", err)
			second <- err
		case err := <-started:
			t.Errorf("Start returned %v while Shutdown was waiting for the handler", err)
			started <- err
		default:
		}
		close(release)
		if err := await(t, first, "first Shutdown"); err != nil {
			t.Fatalf("first Shutdown = %v, want nil", err)
		}
		if err := await(t, second, "second Shutdown"); err != nil || !handlerDone.Load() {
			t.Fatalf("second Shutdown = %v with the handler done: %v, want nil after the handler", err, handlerDone.Load())
		}
		if err := await(t, started, "Start"); !errors.Is(err, ErrStopped) {
			t.Fatalf("Start after Shutdown = %v, want ErrStopped", err)
		}
	})
}

func TestLifecycleCallFromAHookOfTheSameBotOrManagerFailsAtOnce(t *testing.T) {
	cases := []struct {
		name string
		run  func(t *testing.T, call func(ctx context.Context, op func(context.Context) error))
	}{
		{"start hook installs a plugin on its bot", func(t *testing.T, call func(context.Context, func(context.Context) error)) {
			b, _ := newTestBot()
			b.OnStart(func(ctx context.Context, b *Bot) error {
				call(ctx, func(ctx context.Context) error { return b.Install(ctx, NewPlugin("p")) })
				return nil
			})
			start(t, b)
			stop(t, b)
		}},
		{"stop hook uninstalls a plugin from its bot", func(t *testing.T, call func(context.Context, func(context.Context) error)) {
			b, _ := newTestBot()
			p, other := NewPlugin("p"), NewPlugin("other")
			p.OnStop(func(ctx context.Context, b *Bot) error {
				call(ctx, func(ctx context.Context) error { return b.Uninstall(ctx, other) })
				return nil
			})
			install(t, b, p)
			install(t, b, other)
			start(t, b)
			if err := b.Uninstall(t.Context(), p); err != nil {
				t.Fatal(err)
			}
			stop(t, b)
		}},
		{"start hook of a bot registers a bot on the manager that starts it", func(t *testing.T, call func(context.Context, func(context.Context) error)) {
			m := NewManager()
			a, _ := newAppBot("a")
			a.OnStart(func(ctx context.Context, _ *Bot) error {
				other, _ := newAppBot("other")
				call(ctx, func(ctx context.Context) error { return m.Register(ctx, other) })
				return nil
			})
			register(t, m, a)
			startManager(t, m)
			stopManager(t, m)
		}},
		{"start hook of a bot registers a bot on the running manager that registers it", func(t *testing.T, call func(context.Context, func(context.Context) error)) {
			m := NewManager()
			startManager(t, m)
			a, _ := newAppBot("a")
			a.OnStart(func(ctx context.Context, _ *Bot) error {
				other, _ := newAppBot("other")
				call(ctx, func(ctx context.Context) error { return m.Register(ctx, other) })
				return nil
			})
			register(t, m, a)
			stopManager(t, m)
		}},
		{"stop hook of a bot shuts down the manager that unregisters it", func(t *testing.T, call func(context.Context, func(context.Context) error)) {
			m := NewManager()
			a, _ := newAppBot("a")
			a.OnStop(func(ctx context.Context, _ *Bot) error {
				call(ctx, m.Shutdown)
				return nil
			})
			register(t, m, a)
			startManager(t, m)
			if err := m.Unregister(t.Context(), "a"); err != nil {
				t.Fatal(err)
			}
			stopManager(t, m)
		}},
		{"stop hook of a bot unregisters a bot from the manager that shuts it down", func(t *testing.T, call func(context.Context, func(context.Context) error)) {
			m := NewManager()
			a, _ := newAppBot("a")
			a.OnStop(func(ctx context.Context, _ *Bot) error {
				call(ctx, func(ctx context.Context) error { return m.Unregister(ctx, "other") })
				return nil
			})
			other, _ := newAppBot("other")
			register(t, m, a)
			register(t, m, other)
			startManager(t, m)
			stopManager(t, m)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tc.run(t, func(ctx context.Context, op func(context.Context) error) {
					ctx, cancel := context.WithTimeout(ctx, time.Hour)
					defer cancel()
					begin := time.Now()
					if err := op(ctx); !errors.Is(err, ErrLifecycleBusy) || time.Since(begin) != 0 {
						t.Errorf("the call from the hook = %v after %v, want ErrLifecycleBusy at once", err, time.Since(begin))
					}
				})
			})
		})
	}
}

func TestCtxKeptFromAHookWaitsForItsTurnAfterTheHookReturned(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := newTestBot()
		kept := make(chan context.Context, 1)
		b.OnStart(func(ctx context.Context, _ *Bot) error {
			kept <- ctx
			return nil
		})
		release := make(chan struct{})
		slow := NewPlugin("slow")
		slow.OnStart(func(context.Context, *Bot) error {
			<-release
			return nil
		})
		install(t, b, slow)
		started := make(chan error, 1)
		go func() { started <- b.Start(t.Context()) }()
		synctest.Wait()
		ctx := <-kept
		installed := make(chan error, 1)
		go func() { installed <- b.Install(ctx, NewPlugin("p")) }()
		synctest.Wait()
		close(release)
		if err := <-started; err != nil {
			t.Fatal(err)
		}
		if err := <-installed; err != nil {
			t.Fatalf("Install with a ctx kept from a start hook that has returned = %v, want nil", err)
		}
		stop(t, b)
	})
}

type disconnectStore struct {
	store.Store
	cancel context.CancelFunc
}

func (s *disconnectStore) SetNX(ctx context.Context, key string, val []byte, ttl time.Duration) (bool, error) {
	ok, err := s.Store.SetNX(ctx, key, val, ttl)
	if s.cancel != nil {
		s.cancel()
	}
	return ok, err
}

func (s *disconnectStore) CompareAndSwap(ctx context.Context, key string, oldVal, newVal []byte, ttl time.Duration) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return s.Store.CompareAndSwap(ctx, key, oldVal, newVal, ttl)
}

func TestRejectedEventReleasesItsDedupMarker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &disconnectStore{Store: store.NewMemory()}
		b, _ := newTestBot(WithStore(s), WithMaxConcurrency(1), WithMaxQueuedPerSession(1))
		release := make(chan struct{})
		count, handled := counted()
		b.OnCommand("block").Handle(func(*Ctx) error {
			<-release
			return nil
		})
		b.OnCommand("ping").Handle(count)
		start(t, b)
		dispatch(t, b, groupMsg("1", "m1", "block"))
		synctest.Wait()
		dispatch(t, b, groupMsg("2", "m2", "ping"))
		p3 := groupMsg("3", "m3", "ping")
		ctx, cancel := context.WithCancel(t.Context())
		s.cancel = cancel
		err := b.Dispatch(ctx, p3)
		s.cancel = nil
		if !errors.Is(err, ErrOverloaded) {
			t.Fatalf("Dispatch with a full queue = %v, want ErrOverloaded", err)
		}
		close(release)
		synctest.Wait()
		dispatch(t, b, p3)
		synctest.Wait()
		stop(t, b)
		if n := handled.Load(); n != 2 {
			t.Fatalf("ping handled %d times, want 2", n)
		}
	})
}

var errLostReply = errors.New("reply lost")

type lostReplyStore struct {
	store.Store
	lost atomic.Bool
}

func (s *lostReplyStore) SetNX(ctx context.Context, key string, val []byte, ttl time.Duration) (bool, error) {
	ok, err := s.Store.SetNX(ctx, key, val, ttl)
	if err == nil && s.lost.CompareAndSwap(false, true) {
		return false, errLostReply
	}
	return ok, err
}

func TestClaimErrorReleasesItsDedupMarker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := newTestBot(WithStore(&lostReplyStore{Store: store.NewMemory()}))
		count, handled := counted()
		b.OnCommand("ping").Handle(count)
		start(t, b)
		p := groupMsg("1", "m1", "ping")
		if err := b.Dispatch(t.Context(), p); !errors.Is(err, errLostReply) {
			t.Fatalf("Dispatch when SetNX fails = %v, want the SetNX error", err)
		}
		dispatch(t, b, p)
		synctest.Wait()
		stop(t, b)
		if n := handled.Load(); n != 1 {
			t.Fatalf("ping handled %d times, want 1", n)
		}
	})
}

var errStoreDown = errors.New("store is down")

type downSetNXStore struct{ store.Store }

func (downSetNXStore) SetNX(context.Context, string, []byte, time.Duration) (bool, error) {
	return false, errStoreDown
}

func TestClaimErrorKeepsAnotherInstancesDedupMarker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		shared := store.NewMemory()
		a, _ := newTestBot(WithStore(shared))
		b, _ := newTestBot(WithStore(downSetNXStore{shared}))
		count, handled := counted()
		for _, bot := range []*Bot{a, b} {
			bot.OnCommand("ping").Handle(count)
			start(t, bot)
		}
		p := groupMsg("1", "m1", "ping")
		dispatch(t, a, p)
		synctest.Wait()
		if err := b.Dispatch(t.Context(), p); !errors.Is(err, errStoreDown) {
			t.Fatalf("Dispatch when SetNX fails = %v, want the SetNX error", err)
		}
		dispatch(t, a, p)
		synctest.Wait()
		stop(t, a)
		stop(t, b)
		if n := handled.Load(); n != 1 {
			t.Fatalf("ping handled %d times, want 1", n)
		}
	})
}

func TestPanicIsReportedAndBotKeepsRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var reported recorder[error]
		b, _ := newTestBot(WithOnError(func(_ *Ctx, err error) { reported.add(err) }))
		count, handled := counted()
		// panic 的值带换行时，按第一个换行拆不出调用栈，所以 PanicError 把两样分开给出。
		const value = "boom\nsecond line"
		b.OnCommand("boom").Handle(func(*Ctx) error { panic(value) })
		b.OnCommand("ping").Handle(count)
		start(t, b)
		dispatch(t, b, groupMsg("1", "m1", "boom"))
		dispatch(t, b, groupMsg("2", "m1", "ping"))
		synctest.Wait()
		stop(t, b)
		errs := reported.all()
		if len(errs) != 1 || !errors.Is(errs[0], ErrPanic) || handled.Load() != 1 {
			t.Fatalf("reported = %v, ping handled = %d", errs, handled.Load())
		}
		pe, ok := errors.AsType[*PanicError](errs[0])
		if !ok || pe.Value != value || !bytes.Contains(pe.Stack, []byte("TestPanicIsReportedAndBotKeepsRunning")) {
			t.Fatalf("reported %#v, want a *PanicError with the panic value and the stack of the handler", errs[0])
		}
	})
}

func problems(t *testing.T, logs []byte) []string {
	t.Helper()
	var got []string
	for line := range bytes.Lines(logs) {
		var rec struct {
			Level, Msg, Appid, Err string
			Count                  *int
		}
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Level != "WARN" && rec.Level != "ERROR" {
			continue
		}
		s := rec.Level + " " + rec.Msg + " appid=" + rec.Appid
		if rec.Count != nil {
			s += " count=" + strconv.Itoa(*rec.Count)
		}
		got = append(got, s+" err="+rec.Err)
	}
	return got
}

func TestStopHooksGetTimeAfterTheShutdownCtxEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := newTestBot()
		const handlerTakes = 10 * time.Second
		b.OnCommand("slow").Handle(func(*Ctx) error {
			time.Sleep(handlerTakes)
			return nil
		})
		b.OnStop(func(ctx context.Context, _ *Bot) error {
			<-ctx.Done()
			return nil
		})
		var notified recorder[error]
		p := NewPlugin("p")
		p.OnStop(func(ctx context.Context, _ *Bot) error {
			select {
			case <-time.After(time.Second):
				notified.add(nil)
			case <-ctx.Done():
				notified.add(ctx.Err())
			}
			return nil
		})
		install(t, b, p)
		start(t, b)
		dispatch(t, b, groupMsg("1", "m1", "slow"))
		synctest.Wait()

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		begin := time.Now()
		if err := b.Shutdown(ctx); err != nil {
			t.Fatal(err)
		}
		if got := notified.all(); !slices.Equal(got, []error{nil}) {
			t.Errorf("the stop hook of p saw ctx errors %v, want it to finish its work", got)
		}
		if took, want := time.Since(begin), handlerTakes+detachedTimeout; took != want {
			t.Errorf("Shutdown returned after %v, want %v", took, want)
		}
	})
}

func TestForcedShutdownDropsQueuedEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		shared := store.NewMemory()
		var reported recorder[error]
		var logs bytes.Buffer
		b, f := newTestBot(WithStore(shared), WithOnError(func(_ *Ctx, err error) { reported.add(err) }), WithLogger(slog.New(slog.NewJSONHandler(&logs, nil))))
		var handled recorder[string]
		On[event.Event](b).Handle(func(c *Ctx, _ event.Event) error {
			if c.Text() == "block" {
				<-c.Done()
				return nil
			}
			handled.add(c.Event().ID())
			return errors.New("handled during shutdown")
		})
		start(t, b)
		queued := []*event.Payload{groupMsg("2", "m1", "ping"), groupInteraction("3", event.InteractionButton)}
		dispatch(t, b, groupMsg("1", "m1", "block"))
		for _, p := range queued {
			dispatch(t, b, p)
		}
		synctest.Wait()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := b.Shutdown(ctx); err != nil {
			t.Fatal(err)
		}
		if got := handled.all(); len(got) != 0 {
			t.Errorf("handlers ran for %v after Shutdown gave up, want none", got)
		}
		if got := reported.all(); len(got) != 0 {
			t.Errorf("OnError got %v, want nothing", got)
		}
		checkCalls(t, f, nil)
		if got, want := problems(
			t,
			logs.Bytes(),
		), []string{"ERROR queued events dropped appid=app count=2 err=context deadline exceeded"}; !slices.Equal(got, want) {
			t.Errorf("logged %q, want %q", got, want)
		}

		other, _ := newTestBot(WithStore(shared))
		var redelivered recorder[string]
		On[event.Event](other).Handle(func(c *Ctx, _ event.Event) error {
			redelivered.add(c.Event().ID())
			return nil
		})
		start(t, other)
		for _, p := range queued {
			dispatch(t, other, p)
		}
		synctest.Wait()
		stop(t, other)
		if got, want := redelivered.all(), []string{"GROUP_AT_MESSAGE_CREATE:2", "INTERACTION_CREATE:3"}; !slices.Equal(got, want) {
			t.Fatalf("the other instance handled %v, want %v", got, want)
		}
	})
}

func TestWithSessionKeyFunc(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var defaults recorder[string]
		b, _ := newTestBot(WithSessionKeyFunc(func(ev event.Event, def string) string {
			defaults.add(def)
			if m, ok := ev.(*event.GroupAtMessage); ok {
				return "g:" + m.GroupOpenID
			}
			return ""
		}))
		release := make(chan struct{})
		var trace recorder[string]
		b.OnCommand("ping").Handle(func(c *Ctx) error {
			trace.add("start " + c.SessionKey() + " " + c.Route().Args)
			if c.Route().Args == "slow" {
				<-release
			}
			trace.add("end " + c.Route().Args)
			return nil
		})
		start(t, b)
		dispatch(t, b, groupMsg("1", "m1", "ping slow"))
		synctest.Wait()
		dispatch(t, b, groupMsg("2", "m2", "ping fast"))
		synctest.Wait()
		if got, want := trace.all(), []string{"start g:g1 slow"}; !slices.Equal(got, want) {
			t.Fatalf("trace while m1 is handled = %q, want %q", got, want)
		}
		close(release)
		synctest.Wait()
		dispatch(t, b, c2cMsg("3", "u1", "ping c2c"))
		synctest.Wait()
		stop(t, b)
		if got, want := trace.all(), []string{
			"start g:g1 slow",
			"end slow",
			"start g:g1 fast",
			"end fast",
			"start u:u1 c2c",
			"end c2c",
		}; !slices.Equal(got, want) {
			t.Fatalf("trace = %q, want %q", got, want)
		}
		if got, want := defaults.all(), []string{"g:g1:m1", "g:g1:m2", "u:u1"}; !slices.Equal(got, want) {
			t.Fatalf("defaults passed to f = %q, want %q", got, want)
		}
	})
}

func BenchmarkDispatch(b *testing.B) {
	bot, _ := newTestBot()
	bot.OnCommand("ping").Handle(noop)
	ctx := context.Background()
	if err := bot.Start(ctx); err != nil {
		b.Fatal(err)
	}
	payloads := make([]*event.Payload, b.N)
	for i := range payloads {
		payloads[i] = groupMsg(strconv.Itoa(i), "m"+strconv.Itoa(i%64), "ping")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for _, p := range payloads {
		for {
			err := bot.Dispatch(ctx, p)
			if !errors.Is(err, ErrOverloaded) {
				if err != nil {
					b.Fatal(err)
				}
				break
			}
			runtime.Gosched()
		}
	}
	if err := bot.Shutdown(ctx); err != nil {
		b.Fatal(err)
	}
}

func BenchmarkDispatchDuplicate(b *testing.B) {
	bot, _ := newTestBot()
	bot.OnCommand("ping").Handle(noop)
	ctx := context.Background()
	if err := bot.Start(ctx); err != nil {
		b.Fatal(err)
	}
	p := groupMsg("1", "m1", "ping")
	if err := bot.Dispatch(ctx, p); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := bot.Dispatch(ctx, p); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	if err := bot.Shutdown(ctx); err != nil {
		b.Fatal(err)
	}
}
