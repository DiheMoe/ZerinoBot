package zerino

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type logSignal struct {
	msg  string
	ch   chan struct{}
	once sync.Once
}

func signalOn(msg string) *logSignal { return &logSignal{msg: msg, ch: make(chan struct{})} }

func (h *logSignal) Enabled(context.Context, slog.Level) bool { return true }

func (h *logSignal) Handle(_ context.Context, r slog.Record) error {
	if r.Message == h.msg {
		h.once.Do(func() { close(h.ch) })
	}
	return nil
}

func (h *logSignal) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h *logSignal) WithGroup(string) slog.Handler { return h }

func TestListenAndServeLetsInFlightHandlersFinish(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		running := signalOn("bot started")
		b, _ := newTestBot(WithLogger(slog.New(running)))
		entered, release := make(chan struct{}), make(chan struct{})
		var handled recorder[error]
		b.OnMessage().Handle(func(c *Ctx) error {
			close(entered)
			select {
			case <-release:
			case <-c.Done():
			}
			handled.add(c.Err())
			return nil
		})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- b.ListenAndServe(ctx, "127.0.0.1:0", http.NotFoundHandler()) }()
		<-running.ch
		dispatch(t, b, groupMsg("1", "m1", "hi"))
		<-entered

		cancel()
		synctest.Wait()
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("ListenAndServe = %v, want nil after the ctx ends", err)
		}
		if got := handled.all(); !slices.Equal(got, []error{nil}) {
			t.Fatalf("the handler saw ctx errors %v, want it to finish uncanceled", got)
		}
	})
}

func TestListenAndServeReturnsStartError(t *testing.T) {
	b, _ := newTestBot()
	boom := errors.New("boom")
	p := NewPlugin("broken")
	p.OnStart(func(context.Context, *Bot) error { return boom })
	if err := b.Install(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	addr := freeAddr(t)
	done := make(chan error, 1)
	go func() { done <- b.ListenAndServe(t.Context(), addr, http.NotFoundHandler()) }()
	if err := await(t, done, "ListenAndServe of a bot that fails to start"); !errors.Is(err, boom) {
		t.Fatalf("ListenAndServe = %v, want the start error boom", err)
	}
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatalf("listen on the address after the failed start = %v, want ListenAndServe to have closed it", err)
	}
	ln.Close()
}

func serveRunningBot(t *testing.T, b *Bot, h http.Handler) (addr string, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	addr = freeAddr(t)
	// Install 持锁期间 ListenAndServe 已完成监听并阻塞在 Start，synctest.Wait 可同步。
	entered, release := make(chan struct{}), make(chan struct{})
	slow := NewPlugin("slow")
	slow.OnStart(func(context.Context, *Bot) error {
		close(entered)
		<-release
		return nil
	})
	installed := make(chan error, 1)
	go func() { installed <- b.Install(t.Context(), slow) }()
	<-entered
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- b.ListenAndServe(ctx, addr, h) }()
	synctest.Wait()
	close(release)
	if err := <-installed; err != nil {
		t.Fatal(err)
	}
	return addr, cancel, served
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func TestListenAndServeDoesNotWaitOutTheGraceForALongPoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := newTestBot()
		polling := make(chan struct{})
		b.HandleHTTP("POST /poll", serve(func(_ http.ResponseWriter, r *http.Request) {
			close(polling)
			<-r.Context().Done()
		}))
		start(t, b)
		addr, cancel, done := serveRunningBot(t, b, b.HTTPHandler())
		conn, err := new(net.Dialer).DialContext(t.Context(), "tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		// 故意留未发完的请求体，防止 net/http 后台读连接阻塞 synctest 时间推进。
		if _, err := io.WriteString(conn, "POST /poll HTTP/1.1\r\nHost: bot\r\nContent-Length: 1\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		<-polling

		begin := time.Now()
		cancel()
		if err := <-done; err != nil {
			t.Errorf("ListenAndServe = %v, want nil", err)
		}
		if took := time.Since(begin); took != drainTimeout {
			t.Errorf("ListenAndServe returned after %v, want %v", took, drainTimeout)
		}
		conn.Close()
		ctx, cancelShutdown := context.WithTimeout(t.Context(), time.Second)
		defer cancelShutdown()
		if err := b.Shutdown(ctx); err != nil {
			t.Fatal(err)
		}
		// 未读完请求体时 net/http 会在 handler 返回后多等 500ms 才关连接。
		time.Sleep(time.Second)
	})
}

func TestManagerListenAndServeKeepsServingWhenSomeBotsFailToStart(t *testing.T) {
	m := NewManager()
	var got recorder[string]
	register(t, m, appRecorder("good", &got))
	failed := signalOn("start bot")
	bad, _ := newAppBot("bad", WithLogger(slog.New(failed)))
	p := NewPlugin("broken")
	p.OnStart(func(context.Context, *Bot) error { return errors.New("boom") })
	if err := bad.Install(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	register(t, m, bad)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- m.ListenAndServe(ctx, "127.0.0.1:0", http.NotFoundHandler()) }()
	await(t, failed.ch, "the error log of the bot that failed to start")
	if err := dispatchTo(t.Context(), m, "good", groupMsg("1", "m1", "ping")); err != nil {
		t.Fatalf("Dispatch to the good bot = %v", err)
	}
	cancel()
	if err := await(t, done, "ListenAndServe"); err != nil {
		t.Fatalf("ListenAndServe = %v, want nil after the ctx ends", err)
	}
	if !slices.Equal(got.all(), []string{"good"}) {
		t.Fatalf("handled by %v, want [good]", got.all())
	}
}
