package zerino

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func register(t *testing.T, m *Manager, b *Bot) {
	t.Helper()
	if err := m.Register(t.Context(), b); err != nil {
		t.Fatal(err)
	}
}

func startManager(t *testing.T, m *Manager) {
	t.Helper()
	if err := m.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func stopManager(t *testing.T, m *Manager) {
	t.Helper()
	if err := m.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func appRecorder(appID string, got *recorder[string], opts ...Option) *Bot {
	b, _ := newAppBot(appID, opts...)
	b.OnCommand("ping").Handle(func(c *Ctx) error {
		got.add(c.AppID())
		return nil
	})
	return b
}

func TestManagerStartRemovesBotsThatFail(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager()
		var got recorder[string]
		register(t, m, appRecorder("good", &got))
		bad, _ := newAppBot("bad")
		boom := errors.New("boom")
		bad.OnStart(func(context.Context, *Bot) error { return boom })
		register(t, m, bad)

		err := m.Start(t.Context())
		if !errors.Is(err, boom) || !strings.Contains(err.Error(), "bad") {
			t.Fatalf("Start = %v, want an error that wraps boom and names the bad bot", err)
		}
		if _, ok := m.Bot("bad"); ok {
			t.Fatal("the bot that failed to start is still registered")
		}
		if err := dispatchTo(t.Context(), m, "good", groupMsg("1", "m1", "ping")); err != nil {
			t.Fatalf("Dispatch to the good bot = %v", err)
		}
		synctest.Wait()
		if !slices.Equal(got.all(), []string{"good"}) {
			t.Fatalf("handled by %v, want [good]", got.all())
		}
		stopManager(t, m)
	})
}

func TestManagerBotsCanUnregisterWhileIterating(t *testing.T) {
	// synctest 无法检测等锁死锁，这里用真实时间。
	m := NewManager()
	bots := m.Bots()
	for _, id := range []string{"a", "b"} {
		b, _ := newAppBot(id)
		register(t, m, b)
	}
	done := make(chan []string)
	go func() {
		var seen []string
		for b := range bots {
			seen = append(seen, b.AppID())
			if err := m.Unregister(t.Context(), b.AppID()); err != nil {
				t.Error(err)
			}
		}
		done <- seen
	}()
	seen := await(t, done, "unregistering every bot from Bots")
	slices.Sort(seen)
	if want := []string{"a", "b"}; !slices.Equal(seen, want) {
		t.Fatalf("Bots yielded %v, want %v", seen, want)
	}
	if left := slices.Collect(bots); len(left) != 0 {
		t.Fatalf("Bots after unregistering all = %v, want none", left)
	}
}

func TestManagerUnregisterRemovesBotWhoseHookGaveUpWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		other, _ := newAppBot("other")
		release := make(chan struct{})
		other.OnStart(func(context.Context, *Bot) error {
			<-release
			return nil
		})
		started := make(chan error, 1)
		go func() { started <- other.Start(t.Context()) }()
		synctest.Wait()

		m := NewManager()
		a, _ := newAppBot("a")
		a.OnStop(func(ctx context.Context, _ *Bot) error {
			ctx, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			return other.Shutdown(ctx)
		})
		register(t, m, a)
		startManager(t, m)
		if err := m.Unregister(t.Context(), "a"); !errors.Is(err, ErrLifecycleBusy) {
			t.Errorf("Unregister = %v, want the error of the stop hook", err)
		}
		if err := dispatchTo(t.Context(), m, "a", groupMsg("1", "m1", "ping")); !errors.Is(err, ErrUnknownApp) {
			t.Errorf("Dispatch after Unregister = %v, want ErrUnknownApp", err)
		}
		close(release)
		if err := await(t, started, "Start"); err != nil {
			t.Fatal(err)
		}
		stop(t, other)
		stopManager(t, m)
	})
}

func TestManagerShutdownRetriesBotThatWasBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager()
		a, _ := newAppBot("a")
		other, _ := newAppBot("other")
		register(t, m, a)
		register(t, m, other)
		startManager(t, m)

		release := make(chan struct{})
		p := NewPlugin("slow")
		p.OnStart(func(context.Context, *Bot) error {
			<-release
			return nil
		})
		installed := make(chan error, 1)
		go func() { installed <- a.Install(t.Context(), p) }()
		synctest.Wait()

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := m.Shutdown(ctx); !errors.Is(err, ErrLifecycleBusy) {
			t.Fatalf("Shutdown while a is installing a plugin = %v, want ErrLifecycleBusy", err)
		}
		if a.stopped() || !other.stopped() {
			t.Fatalf("after the first Shutdown a stopped: %v, other stopped: %v, want only other", a.stopped(), other.stopped())
		}
		close(release)
		if err := await(t, installed, "Install"); err != nil {
			t.Fatal(err)
		}
		stopManager(t, m)
		if !a.stopped() {
			t.Fatal("a is still running after the second Shutdown")
		}
	})
}

func TestManagerShutdownFromABackgroundTaskOfItsBot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager()
		got := make(chan error, 1)
		p := NewPlugin("p")
		p.Background(func(ctx context.Context, _ *Bot) {
			got <- m.Shutdown(ctx)
			<-ctx.Done()
		})
		release := make(chan struct{})
		slow := NewPlugin("slow")
		slow.OnStart(func(context.Context, *Bot) error {
			<-release
			return nil
		})
		a, _ := newAppBot("a")
		install(t, a, p)
		install(t, a, slow)
		other, _ := newAppBot("other")
		register(t, m, other)
		startManager(t, m)
		registered := make(chan error, 1)
		go func() { registered <- m.Register(t.Context(), a) }()
		synctest.Wait()
		close(release)
		if err := await(t, registered, "Register"); err != nil {
			t.Fatal(err)
		}
		if err := <-got; err == nil {
			t.Fatal("Shutdown from a background task of a registered bot = nil, want an error")
		}
		if err := dispatchTo(t.Context(), m, "other", groupMsg("1", "m1", "ping")); err != nil {
			t.Fatalf("Dispatch to the other bot after the refused Shutdown = %v, want nil", err)
		}
		stopManager(t, m)
		if !a.stopped() || !other.stopped() {
			t.Fatal("a bot is still running after the Manager was shut down")
		}
	})
}

func TestManagerShutdownOrUnregisterFromAHandlerWhileTheManagerShutsDown(t *testing.T) {
	cases := []struct {
		name string
		call func(c *Ctx, m *Manager) error
	}{
		{"Shutdown", func(c *Ctx, m *Manager) error { return m.Shutdown(c) }},
		{"Unregister", func(c *Ctx, m *Manager) error { return m.Unregister(c, "a") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := NewManager()
				a, _ := newAppBot("a")
				release := make(chan struct{})
				got := make(chan error, 1)
				a.OnMessage().NoTimeout().Handle(func(c *Ctx) error {
					<-release
					got <- tc.call(c, m)
					return nil
				})
				register(t, m, a)
				startManager(t, m)
				if err := dispatchTo(t.Context(), m, "a", groupMsg("1", "m1", "x")); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()

				ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
				defer cancel()
				stopped := make(chan error, 1)
				go func() { stopped <- m.Shutdown(ctx) }()
				synctest.Wait()
				begin := time.Now()
				close(release)
				if err := <-got; err == nil || time.Since(begin) != 0 {
					t.Errorf("%s from the handler while Shutdown waits for it = %v after %v, want an error at once", tc.name, err, time.Since(begin))
				}
				if err := <-stopped; err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

func TestManagerShutdownBeforeStartIsFinal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager()
		b, _ := newAppBot("a")
		var hooks recorder[string]
		b.OnStart(func(context.Context, *Bot) error {
			hooks.add("start hook")
			return nil
		})
		b.OnStop(func(context.Context, *Bot) error {
			hooks.add("stop hook")
			return nil
		})
		register(t, m, b)
		stopManager(t, m)

		if err := m.Start(t.Context()); !errors.Is(err, ErrStopped) {
			t.Fatalf("Start after Shutdown = %v, want ErrStopped", err)
		}
		if err := b.Start(t.Context()); err == nil {
			_ = b.Shutdown(t.Context())
			t.Fatal("the registered bot could still be started after the Manager was shut down")
		}
		if got := hooks.all(); len(got) != 0 {
			t.Fatalf("hooks ran: %v, want none", got)
		}
	})
}

func TestManagerShutdownWaitsForRegister(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager()
		startManager(t, m)
		b, _ := newAppBot("a")
		release := make(chan struct{})
		b.OnStart(func(context.Context, *Bot) error {
			<-release
			return nil
		})
		registered := make(chan error, 1)
		go func() { registered <- m.Register(t.Context(), b) }()
		synctest.Wait()
		stopped := make(chan error, 1)
		go func() { stopped <- m.Shutdown(t.Context()) }()
		synctest.Wait()
		close(release)
		if err := await(t, registered, "Register"); err != nil {
			t.Fatalf("Register = %v, want nil", err)
		}
		if err := await(t, stopped, "Shutdown"); err != nil {
			t.Fatalf("Shutdown = %v, want nil", err)
		}
		if err := dispatchTo(t.Context(), m, "a", groupMsg("1", "m1", "ping")); !errors.Is(err, ErrNotRunning) {
			_ = b.Shutdown(t.Context())
			t.Fatalf("Dispatch after Register and Shutdown returned = %v, want ErrNotRunning", err)
		}
	})
}
