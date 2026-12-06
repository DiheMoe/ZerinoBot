package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/store"
	"github.com/DiheMoe/ZerinoBot/zerinotest"
)

func runOn(t *testing.T, kit *zerinotest.Harness, srv *fakeServer, rt http.RoundTripper) (stop func()) {
	t.Helper()
	tok, err := kit.Bot().API().Token(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	srv.token = tok
	kit.Stub(http.MethodGet, "/gateway/bot", http.StatusOK, gatewayBotJSON(1, ""))
	// 2 小时假时间上限，避免未走 rt 的无限重连耗尽内存。
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Hour)
	srv.stopRun(cancel)
	var dials atomic.Int32
	guarded := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if dials.Add(1) > maxRequests {
			t.Errorf("Run dialed more than %d times, it is reconnecting in a loop", maxRequests)
			cancel()
			return nil, errors.New("too many dials")
		}
		return rt.RoundTrip(r)
	})
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, kit.Bot(), WithTransport(guarded), WithLogger(slog.New(slog.DiscardHandler)))
	}()
	return func() {
		t.Helper()
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Run = %v, want nil after the ctx is canceled", err)
		}
	}
}

const pingMsg = `{"id":"msg-2","content":" ping","timestamp":"2026-12-02T10:00:00+08:00","group_openid":"G1","author":{"member_openid":"M1"}}`

func startProcess(t *testing.T, st store.Store, srv *fakeServer, rt http.RoundTripper, handled *atomic.Int32) (stop func()) {
	t.Helper()
	kit := zerinotest.New(t, func(b *zerino.Bot) {
		b.OnCommand("ping").Handle(func(*zerino.Ctx) error {
			handled.Add(1)
			return nil
		})
	}, zerino.WithStore(st))
	stopRun := runOn(t, kit, srv, rt)
	return func() {
		t.Helper()
		stopRun()
		if err := kit.Bot().Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func handlePing(t *testing.T, srv *fakeServer) {
	t.Helper()
	srv.ready(t).dispatch(t, 2, "GROUP_AT_MESSAGE_CREATE", "GROUP_AT_MESSAGE_CREATE:e2", pingMsg)
	synctest.Wait()
}

func replayingLogin(t *testing.T, srv *fakeServer) int {
	t.Helper()
	sc := srv.hello(t)
	var m gatewayMsg
	if err := json.Unmarshal(sc.next(t).payload, &m); err != nil {
		t.Fatal(err)
	}
	switch m.Op {
	case opResume:
		sc.dispatch(t, 2, "GROUP_AT_MESSAGE_CREATE", "GROUP_AT_MESSAGE_CREATE:e2", pingMsg)
		sc.send(t, golden(t, "resumed.json"))
	case opIdentify:
		sc.send(t, golden(t, "ready.json"))
	default:
		t.Fatalf("client sent op %d, want Resume or Identify", m.Op)
	}
	synctest.Wait()
	return m.Op
}

func failingUntil(until time.Time, rt http.RoundTripper) http.RoundTripper {
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if time.Now().Before(until) {
			return nil, errors.New("network is unreachable")
		}
		return rt.RoundTrip(r)
	})
}

func TestSessionExpiresBeforeDedupMarkers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := store.NewMemory()
		srv := newFakeServer(t)
		var handled atomic.Int32
		stop := startProcess(t, st, srv, srv.transport(), &handled)
		handlePing(t, srv)
		stop()

		time.Sleep(sessionTTL - time.Nanosecond)
		rt := failingUntil(time.Now().Add(sessionTTL-maxBackoff-time.Second), srv.transport())
		stop = startProcess(t, st, srv, rt, &handled)
		if op := replayingLogin(t, srv); op != opResume {
			t.Fatalf("login op = %d, want Resume", op)
		}
		stop()
		if n := handled.Load(); n != 1 {
			t.Fatalf("handler ran %d times, want 1", n)
		}
	})
}

func TestLoadedSessionExpiresSessionTTLAfterLoading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := store.NewMemory()
		srv := newFakeServer(t)
		var handled atomic.Int32
		stop := startProcess(t, st, srv, srv.transport(), &handled)
		handlePing(t, srv)
		stop()

		time.Sleep(sessionTTL - time.Nanosecond)
		rt := failingUntil(time.Now().Add(sessionTTL+time.Second), srv.transport())
		stop = startProcess(t, st, srv, rt, &handled)
		if op := replayingLogin(t, srv); op != opIdentify {
			t.Fatalf("login op = %d, want Identify", op)
		}
		stop()
	})
}

func TestUnfinishedLoginsDoNotKeepTheSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := store.NewMemory()
		srv := newFakeServer(t)
		var handled atomic.Int32
		stop := startProcess(t, st, srv, srv.transport(), &handled)
		handlePing(t, srv)
		stop()
		saved := time.Now()

		for i := 1; i <= 4; i++ {
			time.Sleep(time.Until(saved.Add(time.Duration(i) * 4 * time.Minute)))
			stop = startProcess(t, st, srv, srv.transport(), &handled)
			srv.hello(t).next(t)
			time.Sleep(time.Minute)
			stop()
		}

		time.Sleep(time.Until(saved.Add(20 * time.Minute)))
		stop = startProcess(t, st, srv, srv.transport(), &handled)
		replayingLogin(t, srv)
		stop()
		if n := handled.Load(); n != 1 {
			t.Fatalf("handler ran %d times, want 1", n)
		}
	})
}
