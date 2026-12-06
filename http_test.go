package zerino

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func request(h http.Handler, method, target string) (int, string) {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), method, target, nil))
	return w.Code, w.Body.String()
}

func serve(h http.HandlerFunc) func(*Bot) http.Handler {
	return func(*Bot) http.Handler { return h }
}

func writeString(s string) func(*Bot) http.Handler {
	return serve(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, s) })
}

type httpCase struct {
	bot    *Bot
	method string
	target string
	code   int
	body   string // 只在 code 是 200 时比较
}

func checkRequests(t *testing.T, cases []httpCase) {
	t.Helper()
	for _, c := range cases {
		code, body := request(c.bot.HTTPHandler(), c.method, c.target)
		if code != c.code || (code == http.StatusOK && body != c.body) {
			t.Errorf("%s %s on bot %s = %d %q, want %d %q", c.method, c.target, c.bot.AppID(), code, body, c.code, c.body)
		}
	}
}

func TestHTTPHandlerRoutesRequestsToPlugins(t *testing.T) {
	var made recorder[string]
	p := NewPlugin("p")
	p.HandleHTTP("GET /items/{id}", func(b *Bot) http.Handler {
		made.add(b.AppID())
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, b.AppID()+" "+r.PathValue("id"))
		})
	})
	a, _ := newAppBot("a")
	b, _ := newAppBot("b")
	a.HandleHTTP("GET /status", writeString("ok"))
	install(t, a, p)
	start(t, a)
	start(t, b)
	install(t, b, p)
	checkRequests(t, []httpCase{
		{a, http.MethodGet, "/items/42", http.StatusOK, "a 42"},
		{b, http.MethodGet, "/items/7", http.StatusOK, "b 7"},
		{a, http.MethodGet, "/status", http.StatusOK, "ok"},
		{b, http.MethodGet, "/status", http.StatusNotFound, ""},
		{a, http.MethodGet, "/unknown", http.StatusNotFound, ""},
	})
	if got, want := made.all(), []string{"a", "b"}; !slices.Equal(got, want) {
		t.Errorf("the HTTP handler was made for %q, want once for each Bot %q", got, want)
	}
	stop(t, a)
	stop(t, b)
}

func TestConflictingHTTPPatterns(t *testing.T) {
	const general, specific = "GET /items/{id}", "/items/latest"
	t.Run("plugin installed on a running bot", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			b, _ := newTestBot()
			first := NewPlugin("first")
			first.HandleHTTP(general, writeString("first"))
			var log recorder[string]
			second := NewPlugin("second")
			second.HandleHTTP(specific, writeString("second"))
			second.OnStart(func(context.Context, *Bot) error {
				log.add("start hook")
				return nil
			})
			second.Background(func(context.Context, *Bot) { log.add("background") })
			start(t, b)
			install(t, b, first)
			err := b.Install(t.Context(), second)
			want := `zerino: HTTP pattern conflict: "/items/latest" of plugin "second" and "GET /items/{id}" of plugin "first"`
			if err == nil || err.Error() != want {
				t.Fatalf("Install = %v, want %s", err, want)
			}
			if !errors.Is(err, ErrHTTPPatternConflict) {
				t.Errorf("Install = %v, want it to wrap ErrHTTPPatternConflict", err)
			}
			synctest.Wait()
			if got := log.all(); len(got) != 0 {
				t.Errorf("the plugin that failed to install ran %q", got)
			}
			if err := b.Uninstall(t.Context(), second); !errors.Is(err, ErrPluginNotInstalled) {
				t.Errorf("Uninstall after the failed Install = %v, want ErrPluginNotInstalled", err)
			}
			checkRequests(t, []httpCase{{b, http.MethodGet, "/items/latest", http.StatusOK, "first"}})
			stop(t, b)
		})
	})
	t.Run("plugin installed after the Bot's pattern", func(t *testing.T) {
		b, _ := newTestBot()
		b.HandleHTTP(specific, writeString("bot"))
		p := NewPlugin("p")
		p.HandleHTTP(general, writeString("p"))
		err := b.Install(t.Context(), p)
		want := `zerino: HTTP pattern conflict: "GET /items/{id}" of plugin "p" and "/items/latest" of the Bot`
		if err == nil || err.Error() != want {
			t.Fatalf("Install = %v, want %s", err, want)
		}
	})
	t.Run("Bot's pattern registered after the plugin", func(t *testing.T) {
		b, _ := newTestBot()
		p := NewPlugin("p")
		p.HandleHTTP(general, writeString("p"))
		install(t, b, p)
		b.HandleHTTP(specific, writeString("bot"))
		err := b.Start(t.Context())
		want := `zerino: HTTP pattern conflict: "/items/latest" of the Bot and "GET /items/{id}" of plugin "p"`
		if err == nil || err.Error() != want {
			t.Fatalf("Start = %v, want %s", err, want)
		}
	})
}

func TestWithHTTPPrefixRelocatesAPlugin(t *testing.T) {
	pattern := serve(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, r.Pattern) })
	p := NewPlugin("p")
	p.HandleHTTP("POST /notify", pattern)
	p.HandleHTTP("example.com/{$}", pattern)
	a, _ := newAppBot("a")
	b, _ := newAppBot("b")
	if err := a.Install(t.Context(), p, WithHTTPPrefix("/hooks/v1")); err != nil {
		t.Fatal(err)
	}
	install(t, b, p)
	start(t, a)
	start(t, b)
	checkRequests(t, []httpCase{
		{a, http.MethodPost, "/hooks/v1/notify", http.StatusOK, "POST /hooks/v1/notify"},
		{a, http.MethodGet, "/hooks/v1/notify", http.StatusMethodNotAllowed, ""},
		{a, http.MethodPost, "/notify", http.StatusNotFound, ""},
		{a, http.MethodGet, "http://example.com/hooks/v1/", http.StatusOK, "example.com/hooks/v1/{$}"},
		{b, http.MethodPost, "/notify", http.StatusOK, "POST /notify"},
	})
	stop(t, a)
	stop(t, b)
}

func TestPluginStopsAfterItsHTTPRequests(t *testing.T) {
	cases := []struct {
		name string
		stop func(ctx context.Context, b *Bot, p *Plugin) error
		code int // 开始卸载或者关停之后，新的请求得到的状态码
	}{
		{"uninstall", func(ctx context.Context, b *Bot, p *Plugin) error { return b.Uninstall(ctx, p) }, http.StatusNotFound},
		{"shutdown", func(ctx context.Context, b *Bot, _ *Plugin) error { return b.Shutdown(ctx) }, http.StatusServiceUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, _ := newTestBot()
				var log recorder[string]
				p := NewPlugin("p")
				p.HandleHTTP("/slow", serve(func(_ http.ResponseWriter, r *http.Request) {
					<-r.Context().Done()
					log.add("request " + r.Context().Err().Error())
				}))
				p.OnStop(func(context.Context, *Bot) error {
					log.add("stop")
					return nil
				})
				install(t, b, p)
				start(t, b)
				h := b.HTTPHandler()
				go request(h, http.MethodGet, "/slow")
				synctest.Wait()

				const timeout = time.Second
				ctx, cancel := context.WithTimeout(t.Context(), timeout)
				defer cancel()
				begin := time.Now()
				stopped := make(chan error, 1)
				go func() { stopped <- tc.stop(ctx, b, p) }()
				synctest.Wait()
				if code, _ := request(h, http.MethodGet, "/slow"); code != tc.code {
					t.Errorf("a new request while stopping got %d, want %d", code, tc.code)
				}
				if err := await(t, stopped, tc.name); err != nil {
					t.Fatal(err)
				}
				if took := time.Since(begin); took != timeout {
					t.Errorf("%s returned after %v, want %v", tc.name, took, timeout)
				}
				if got, want := log.all(), []string{"request context canceled", "stop"}; !slices.Equal(got, want) {
					t.Errorf("order = %q, want %q", got, want)
				}
				stop(t, b)
			})
		})
	}
}

func TestRequestHoldingAnOldTableDoesNotReachAStoppedPlugin(t *testing.T) {
	b, _ := newTestBot()
	var reached recorder[string]
	record := serve(func(_ http.ResponseWriter, r *http.Request) { reached.add(r.URL.Path) })
	b.HandleHTTP("/bot", record)
	p := NewPlugin("p")
	p.HandleHTTP("/plugin", record)
	install(t, b, p)
	start(t, b)
	old := b.table.Load().http
	if err := b.Uninstall(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if code, _ := request(old, http.MethodGet, "/plugin"); code != http.StatusNotFound {
		t.Errorf("a request for the uninstalled plugin got %d, want 404", code)
	}
	stop(t, b)
	if code, _ := request(old, http.MethodGet, "/bot"); code != http.StatusServiceUnavailable {
		t.Errorf("a request for the Bot after Shutdown got %d, want 503", code)
	}
	if got := reached.all(); len(got) != 0 {
		t.Errorf("stopped plugins received %q", got)
	}
}
