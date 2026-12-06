package zerino

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func install(t *testing.T, b *Bot, p *Plugin) {
	t.Helper()
	if err := b.Install(t.Context(), p); err != nil {
		t.Fatal(err)
	}
}

func TestPluginsStartAndStopWithTheBot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := newTestBot()
		var order, running recorder[string]
		b.OnStart(func(context.Context, *Bot) error {
			order.add("bot start")
			return nil
		})
		b.Background(func(ctx context.Context, _ *Bot) {
			running.add("bot")
			<-ctx.Done()
			order.add("bot background " + ctx.Err().Error())
		})
		b.OnStop(func(context.Context, *Bot) error {
			order.add("bot stop")
			return nil
		})
		for _, name := range []string{"p1", "p2"} {
			p := NewPlugin(name)
			p.OnStart(func(ctx context.Context, pb *Bot) error {
				if err := pb.Dispatch(ctx, groupMsg(name, "m1", "x")); !errors.Is(err, ErrNotRunning) {
					t.Errorf("Dispatch in the start hook of %s = %v, want ErrNotRunning", name, err)
				}
				order.add(name + " start")
				return nil
			})
			p.Background(func(ctx context.Context, pb *Bot) {
				if pb != b {
					t.Errorf("the background task of %s got another Bot", name)
				}
				running.add(name)
				<-ctx.Done()
				order.add(name + " background " + ctx.Err().Error())
			})
			p.OnStop(func(context.Context, *Bot) error {
				order.add(name + " stop")
				return nil
			})
			install(t, b, p)
		}
		start(t, b)
		synctest.Wait()
		if got := running.all(); len(got) != 3 {
			t.Fatalf("background tasks running after Start: %v, want the Bot's, p1's and p2's", got)
		}
		stop(t, b)
		want := []string{
			"bot start", "p1 start", "p2 start",
			"p2 background context canceled", "p2 stop",
			"p1 background context canceled", "p1 stop",
			"bot background context canceled", "bot stop",
		}
		if got := order.all(); !slices.Equal(got, want) {
			t.Fatalf("order = %q, want %q", got, want)
		}
	})
}

func TestPluginOnTwoBots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log recorder[string]
		p := NewPlugin("p")
		p.Background(func(ctx context.Context, b *Bot) {
			<-ctx.Done()
			log.add(b.AppID() + " background done")
		})
		p.OnStop(func(_ context.Context, b *Bot) error {
			log.add(b.AppID() + " stop")
			return nil
		})
		a, _ := newAppBot("a")
		b, _ := newAppBot("b")
		for _, bot := range []*Bot{a, b} {
			install(t, bot, p)
			start(t, bot)
		}
		if err := a.Uninstall(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		if got, want := log.all(), []string{"a background done", "a stop"}; !slices.Equal(got, want) {
			t.Fatalf("after uninstalling from a: %q, want %q", got, want)
		}
		stop(t, b)
		stop(t, a)
		if got, want := log.all(), []string{"a background done", "a stop", "b background done", "b stop"}; !slices.Equal(got, want) {
			t.Fatalf("after shutting both down: %q, want %q", got, want)
		}
	})
}

func TestUninstallWaitsForItsHandlersThenStopsThePlugin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := newTestBot()
		var order recorder[string]
		b.OnMessage().Priority(100).Handle(func(c *Ctx) error {
			order.add("bot " + c.Text())
			return nil
		})
		const ctxTimeout, slowFor = time.Second, 3 * time.Second
		p := NewPlugin("p")
		p.OnCommand("slow").Handle(func(c *Ctx) error {
			time.Sleep(slowFor)
			order.add("slow returned with " + fmt.Sprint(c.Err()))
			return nil
		})
		p.OnCommand("forever").NoTimeout().Handle(func(c *Ctx) error {
			<-c.Done()
			order.add("forever " + c.Err().Error())
			return nil
		})
		p.OnCommand("panic").Handle(func(*Ctx) error { panic("boom") })
		p.Background(func(ctx context.Context, _ *Bot) {
			<-ctx.Done()
			order.add("background " + ctx.Err().Error())
		})
		p.OnStop(func(context.Context, *Bot) error {
			order.add("stop")
			return nil
		})
		start(t, b)
		install(t, b, p)
		dispatch(t, b, groupMsg("0", "m0", "panic"))
		dispatch(t, b, groupMsg("1", "m1", "slow"))
		dispatch(t, b, groupMsg("2", "m2", "forever"))
		synctest.Wait()

		ctx, cancel := context.WithTimeout(t.Context(), ctxTimeout)
		defer cancel()
		begin := time.Now()
		uninstalled := make(chan error, 1)
		go func() { uninstalled <- b.Uninstall(ctx, p) }()
		synctest.Wait()
		dispatch(t, b, groupMsg("3", "m3", "slow"))
		if err := await(t, uninstalled, "Uninstall"); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(begin); took != slowFor {
			t.Errorf("Uninstall returned after %v, want %v", took, slowFor)
		}
		want := []string{"bot slow", "forever context canceled", "slow returned with <nil>", "background context canceled", "stop"}
		if got := order.all(); !slices.Equal(got, want) {
			t.Fatalf("order = %q, want %q", got, want)
		}
		stop(t, b)
	})
}

func TestUninstalledPluginDoesNotRunInEventsAlreadyMatching(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := newTestBot()
		var log recorder[string]
		release := make(chan struct{})
		b.OnMessage().Priority(-1).Continue().Handle(func(*Ctx) error {
			<-release
			return nil
		})
		b.OnMessage().Priority(1).Handle(func(*Ctx) error {
			log.add("bot")
			return nil
		})
		p := NewPlugin("p")
		p.OnMessage().Handle(func(*Ctx) error {
			log.add("plugin")
			return nil
		})
		p.OnStop(func(context.Context, *Bot) error {
			log.add("stop")
			return nil
		})
		install(t, b, p)
		start(t, b)
		dispatch(t, b, groupMsg("1", "m1", "x"))
		synctest.Wait()
		if err := b.Uninstall(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		close(release)
		synctest.Wait()
		stop(t, b)
		if got, want := log.all(), []string{"stop", "bot"}; !slices.Equal(got, want) {
			t.Fatalf("ran %q, want %q", got, want)
		}
	})
}

func TestPluginCannotWaitForItself(t *testing.T) {
	cases := []struct {
		name               string
		register           func(b *Bot, p *Plugin, got chan<- error)
		byEvent, byRequest bool
	}{
		{
			name: "handler uninstalls its plugin",
			register: func(b *Bot, p *Plugin, got chan<- error) {
				p.OnMessage().Handle(func(c *Ctx) error {
					got <- b.Uninstall(c, p)
					return nil
				})
			},
			byEvent: true,
		},
		{
			name: "background task uninstalls its plugin",
			register: func(b *Bot, p *Plugin, got chan<- error) {
				p.Background(func(ctx context.Context, _ *Bot) {
					got <- b.Uninstall(ctx, p)
					<-ctx.Done()
				})
			},
		},
		{
			name: "handler shuts the bot down",
			register: func(b *Bot, p *Plugin, got chan<- error) {
				p.OnMessage().Handle(func(c *Ctx) error {
					got <- b.Shutdown(c)
					return nil
				})
			},
			byEvent: true,
		},
		{
			name: "background task shuts the bot down",
			register: func(b *Bot, p *Plugin, got chan<- error) {
				p.Background(func(ctx context.Context, _ *Bot) {
					got <- b.Shutdown(ctx)
					<-ctx.Done()
				})
			},
		},
		{
			name: "HTTP handler uninstalls its plugin",
			register: func(b *Bot, p *Plugin, got chan<- error) {
				p.HandleHTTP("/", serve(func(_ http.ResponseWriter, r *http.Request) {
					got <- b.Uninstall(r.Context(), p)
				}))
			},
			byRequest: true,
		},
		{
			name: "HTTP handler shuts the bot down",
			register: func(b *Bot, p *Plugin, got chan<- error) {
				p.HandleHTTP("/", serve(func(_ http.ResponseWriter, r *http.Request) {
					got <- b.Shutdown(r.Context())
				}))
			},
			byRequest: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, _ := newTestBot()
				got := make(chan error, 1)
				p := NewPlugin("p")
				tc.register(b, p, got)
				install(t, b, p)
				start(t, b)
				if tc.byEvent {
					dispatch(t, b, groupMsg("1", "m1", "x"))
				}
				if tc.byRequest {
					request(b.HTTPHandler(), http.MethodGet, "/")
				}
				if err := <-got; err == nil {
					t.Error("the plugin waited for itself and the call returned nil")
				}
				stop(t, b)
			})
		})
	}
}

func TestInstallAndUninstallFromAHandlerWhileTheBotShutsDown(t *testing.T) {
	cases := []struct {
		name        string
		call        func(c *Ctx, b *Bot, p, other *Plugin) error
		wantStopped bool
	}{
		{"uninstall its own plugin", func(c *Ctx, b *Bot, p, _ *Plugin) error { return b.Uninstall(c, p) }, false},
		{"uninstall another plugin", func(c *Ctx, b *Bot, _, other *Plugin) error { return b.Uninstall(c, other) }, true},
		{"install a new plugin", func(c *Ctx, b *Bot, _, _ *Plugin) error { return b.Install(c, NewPlugin("new")) }, true},
	}
	for _, tc := range cases {
		for _, queued := range []bool{false, true} {
			name := tc.name
			if queued {
				name += " while Shutdown is queued"
			}
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					b, _ := newTestBot()
					release := make(chan struct{})
					got := make(chan error, 1)
					p, other := NewPlugin("p"), NewPlugin("other")
					p.OnMessage().NoTimeout().Handle(func(c *Ctx) error {
						<-release
						got <- tc.call(c, b, p, other)
						return nil
					})
					install(t, b, p)
					install(t, b, other)
					start(t, b)
					dispatch(t, b, groupMsg("1", "m1", "x"))
					synctest.Wait()

					releaseSlow := make(chan struct{})
					installed := make(chan error, 1)
					if queued {
						slow := NewPlugin("slow")
						slow.OnStart(func(context.Context, *Bot) error {
							<-releaseSlow
							return nil
						})
						go func() { installed <- b.Install(t.Context(), slow) }()
						synctest.Wait()
					}
					ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
					defer cancel()
					stopped := make(chan error, 1)
					go func() { stopped <- b.Shutdown(ctx) }()
					synctest.Wait()
					begin := time.Now()
					close(release)
					synctest.Wait()
					close(releaseSlow)
					err := <-got
					if err == nil || errors.Is(err, ErrStopped) != tc.wantStopped || time.Since(begin) != 0 {
						t.Errorf("the call from the handler while Shutdown waits for it = %v after %v, want an error at once that is ErrStopped: %v", err, time.Since(begin), tc.wantStopped)
					}
					if err := <-stopped; err != nil {
						t.Fatal(err)
					}
					if queued {
						if err := <-installed; err != nil {
							t.Fatal(err)
						}
					}
				})
			})
		}
	}
}

func TestRouteUninstallsAnotherPlugin(t *testing.T) {
	b, _ := newTestBot()
	p := NewPlugin("p")
	got := make(chan error, 1)
	b.OnCommand("uninstall").Handle(func(c *Ctx) error {
		got <- b.Uninstall(c, p)
		return nil
	})
	install(t, b, p)
	start(t, b)
	dispatch(t, b, groupMsg("1", "m1", "uninstall"))
	if err := await(t, got, "Uninstall"); err != nil {
		t.Errorf("Uninstall from a route of the Bot = %v, want nil", err)
	}
	stop(t, b)
}

func TestInstallingAnotherPluginKeepsMiddlewares(t *testing.T) {
	b, _ := newTestBot()
	plugin := func(name string, made *atomic.Int32) *Plugin {
		p := NewPlugin(name)
		p.UseRoute(func(next Handler) Handler {
			made.Add(1)
			return next
		})
		p.OnCommand(name).Handle(noop)
		return p
	}
	var beforeStart, afterStart atomic.Int32
	install(t, b, plugin("before", &beforeStart))
	start(t, b)
	install(t, b, plugin("after", &afterStart))
	for range 5 {
		other := NewPlugin("other")
		install(t, b, other)
		if err := b.Uninstall(t.Context(), other); err != nil {
			t.Fatal(err)
		}
	}
	stop(t, b)
	if n := beforeStart.Load(); n != 1 {
		t.Errorf("the middleware of the plugin installed before Start was made %d times, want 1", n)
	}
	if n := afterStart.Load(); n != 1 {
		t.Errorf("the middleware of the plugin installed after Start was made %d times, want 1", n)
	}
}

func TestInstallFailsWhenAStartHookFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := newTestBot()
		var log recorder[string]
		b.OnMessage().Priority(100).Handle(func(*Ctx) error {
			log.add("bot")
			return nil
		})
		boom := errors.New("boom")
		p := NewPlugin("p")
		p.OnStart(func(context.Context, *Bot) error {
			log.add("first start hook")
			return nil
		})
		p.OnStart(func(context.Context, *Bot) error { return boom })
		p.Background(func(ctx context.Context, _ *Bot) {
			log.add("background")
			<-ctx.Done()
		})
		p.OnStop(func(context.Context, *Bot) error {
			log.add("stop")
			return nil
		})
		p.OnCommand("ping").Handle(func(*Ctx) error {
			log.add("plugin")
			return nil
		})
		start(t, b)
		if err := b.Install(t.Context(), p); !errors.Is(err, boom) {
			t.Fatalf("Install = %v, want boom", err)
		}
		dispatch(t, b, groupMsg("1", "m1", "ping"))
		synctest.Wait()
		if err := b.Uninstall(t.Context(), p); !errors.Is(err, ErrPluginNotInstalled) {
			t.Fatalf("Uninstall after a failed Install = %v, want ErrPluginNotInstalled", err)
		}
		install(t, b, NewPlugin("p"))
		stop(t, b)
		if got, want := log.all(), []string{"first start hook", "bot"}; !slices.Equal(got, want) {
			t.Fatalf("ran %q, want %q", got, want)
		}
	})
}

func TestFailedStartStopsThePluginsThatStarted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := newTestBot()
		var log recorder[string]
		b.Background(func(ctx context.Context, _ *Bot) {
			<-ctx.Done()
			log.add("bot background done")
		})
		b.OnStop(func(context.Context, *Bot) error {
			log.add("bot stop")
			return nil
		})
		boom := errors.New("boom")
		for _, name := range []string{"p1", "p2", "failing"} {
			p := NewPlugin(name)
			if name == "failing" {
				p.OnStart(func(context.Context, *Bot) error { return boom })
			}
			p.Background(func(ctx context.Context, _ *Bot) {
				<-ctx.Done()
				log.add(name + " background done")
			})
			p.OnStop(func(context.Context, *Bot) error {
				log.add(name + " stop")
				return nil
			})
			install(t, b, p)
		}
		if err := b.Start(t.Context()); !errors.Is(err, boom) {
			t.Fatalf("Start = %v, want boom", err)
		}
		stop(t, b)
		want := []string{"p2 background done", "p2 stop", "p1 background done", "p1 stop", "bot background done", "bot stop"}
		if got := log.all(); !slices.Equal(got, want) {
			t.Fatalf("ran %q, want %q", got, want)
		}
	})
}

func TestInstallAndUninstallWhileHandlingEvents(t *testing.T) {
	b, _ := newTestBot()
	var mu sync.Mutex
	ran := make(map[string][]string)
	record := func(name string) Handler {
		return func(c *Ctx) error {
			mu.Lock()
			defer mu.Unlock()
			ran[c.Event().ID()] = append(ran[c.Event().ID()], name)
			return nil
		}
	}
	p := NewPlugin("p")
	p.OnMessage().Priority(1).Handle(record("second"))
	p.OnMessage().Continue().Handle(record("first"))
	b.OnMessage().Priority(2).Handle(record("bot"))
	start(t, b)

	const events = 2000
	installed := false
	for i := range events {
		if i%10 == 0 {
			toggle := b.Uninstall
			if !installed {
				toggle = func(ctx context.Context, p *Plugin) error { return b.Install(ctx, p) }
			}
			if err := toggle(t.Context(), p); err != nil {
				t.Fatal(err)
			}
			installed = !installed
		}
		dispatch(t, b, groupMsg(strconv.Itoa(i), "m"+strconv.Itoa(i), "x"))
	}
	if installed {
		if err := b.Uninstall(t.Context(), p); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 10 {
		dispatch(t, b, groupMsg("after-"+strconv.Itoa(i), "m"+strconv.Itoa(i), "x"))
	}
	stop(t, b)

	allowed := []string{"first second", "first bot", "bot"}
	for id, names := range ran {
		got := strings.Join(names, " ")
		if strings.Contains(id, "after-") && got != "bot" {
			t.Errorf("event %s after Uninstall ran %q, want only the route of the Bot", id, got)
		}
		if !slices.Contains(allowed, got) {
			t.Errorf("event %s ran %q, want one of %q", id, got, allowed)
		}
	}
	if len(ran) != events+10 {
		t.Errorf("%d events were handled, want %d", len(ran), events+10)
	}
}
