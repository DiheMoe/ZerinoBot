package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/store"
)

func TestRunAfterAConnectionEnds(t *testing.T) {
	afterResumed := savedAt("session-1", 2002)
	readyOnly := savedAt(readySessionID, 1)
	afterReady := savedAt(readySessionID, 2)

	ready := func(t *testing.T, h *harness) *serverConn {
		t.Helper()
		sc := h.srv.ready(t)
		sc.message(t, 2, "msg-2")
		synctest.Wait()
		return sc
	}
	up := func(login func(*testing.T, *harness) *serverConn, d time.Duration) func(*testing.T, *harness) *serverConn {
		return func(t *testing.T, h *harness) *serverConn {
			sc := login(t, h)
			time.Sleep(d)
			sc.drop()
			return sc
		}
	}
	closed := func(code int) func(*testing.T, *harness) *serverConn {
		return func(t *testing.T, h *harness) *serverConn {
			sc := ready(t, h)
			sc.sendClose(t, code, "intent no permission")
			return sc
		}
	}
	closedWith := func(code int) func(error) bool {
		return func(err error) bool {
			var ce *CloseError
			return errors.As(err, &ce) && ce.Code == code &&
				err.Error() == fmt.Sprintf(`gateway: platform closed the connection with code %d: "intent no permission"`, code)
		}
	}
	badHello := func(t *testing.T, h *harness) *serverConn {
		sc := h.srv.accept()
		start := time.Now()
		sc.expectClosed(t)
		if time.Since(start) != helloTimeout {
			t.Fatalf("client closed the connection %v after it was set up, want %v", time.Since(start), helloTimeout)
		}
		return sc
	}
	identifyRejected := func(t *testing.T, h *harness) *serverConn {
		sc, _ := h.srv.identify(t)
		sc.send(t, `{"op":9,"d":false}`)
		return sc
	}
	notRunning := func(err error) bool { return errors.Is(err, zerino.ErrNotRunning) }

	tests := []struct {
		name   string
		saved  bool                           // Store 里事先有 earlier，所以 Run 第一次登录用 Resume
		before func(t *testing.T, h *harness) // 在 end 之前接受并结束的连接，为 nil 时是一条还没收到 Hello 就断开的连接
		end    func(t *testing.T, h *harness) *serverConn

		stored   *savedSession
		stop     func(error) bool
		next     int
		failures int
	}{
		{name: "close 4006", end: closed(4006), stored: &readyOnly, next: opIdentify, failures: 2},
		{name: "close 4014", end: closed(4014), stored: &readyOnly, stop: closedWith(4014)},
		{name: "op 9 answering the first Identify", end: identifyRejected, stop: func(err error) bool {
			return errors.Is(err, ErrIdentifyRejected) && err.Error() == "gateway: identify rejected (intents 100663296)"
		}},
		{name: "op 9 answering a Resume", saved: true, end: func(t *testing.T, h *harness) *serverConn {
			sc := h.srv.resume(t, earlier)
			sc.send(t, `{"op":9,"d":false}`)
			return sc
		}, stored: &earlier, next: opIdentify, failures: 2},
		{name: "op 9 answering an Identify after RESUMED and close 4006", saved: true, before: func(t *testing.T, h *harness) {
			h.srv.resumed(t, earlier).sendClose(t, 4006, "invalid session")
		}, end: identifyRejected, stored: &afterResumed, next: opIdentify, failures: 2},
		{name: "no Hello", saved: true, end: badHello, stored: &earlier, next: opResume, failures: 2},
		{name: "the Bot is not running", end: func(t *testing.T, h *harness) *serverConn {
			sc := ready(t, h)
			if err := h.bot.Shutdown(t.Context()); err != nil {
				t.Fatal(err)
			}
			sc.message(t, 3, "msg-3")
			return sc
		}, stored: &afterReady, stop: notRunning},
		{name: "heartbeat not acknowledged", end: func(t *testing.T, h *harness) *serverConn {
			sc := ready(t, h)
			time.Sleep(45 * time.Second)
			synctest.Wait()
			h.srv.noACK.Store(true)
			return sc
		}, stored: &afterReady, next: opResume, failures: 1},
		{name: "dropped sessionTTL after READY", end: up(ready, sessionTTL+time.Second), stored: &afterReady, next: opResume, failures: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				h.api.gatewayBot = respond(gatewayBotJSON(1, `{"total":1000,"remaining":1000,"reset_after":86400000,"max_concurrency":5000}`))
				if tt.saved {
					h.store.putSession(t, earlier)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := h.run(ctx)
				if tt.before != nil {
					tt.before(t, h)
				} else {
					h.srv.accept().drop()
				}
				tt.end(t, h).waitClosed()
				ended := time.Now()
				synctest.Wait()

				data, err := h.store.Get(t.Context(), "zerino:app:gateway:0:1")
				var stored savedSession
				if err == nil {
					err = json.Unmarshal(data, &stored)
				}
				switch {
				case tt.stored == nil && !errors.Is(err, store.ErrNotFound):
					t.Fatalf("Store has %s, %v, want no gateway session", data, err)
				case tt.stored != nil && (err != nil || stored != *tt.stored):
					t.Fatalf("Store has %s, %v, want %+v", data, err, *tt.stored)
				}

				if tt.stop != nil {
					select {
					case err := <-done:
						if !tt.stop(err) {
							t.Fatalf("Run = %v", err)
						}
					case <-h.srv.conns:
						t.Fatal("Run connected again")
					}
				} else {
					if tt.next == opResume {
						h.srv.resume(t, *tt.stored)
					} else {
						h.srv.identify(t)
					}
					limit := min(time.Second<<(tt.failures-1), maxBackoff)
					if d := time.Since(ended); d < limit/2 || d > limit {
						t.Fatalf("connected again after %v, want %v to %v", d, limit/2, limit)
					}
					cancel()
					if err := <-done; err != nil {
						t.Fatal(err)
					}
				}
				if warns, n := len(h.logs.find(slog.LevelWarn, "gateway connection ended")), h.api.gatewayBotRequests(); warns != n-1 {
					t.Fatalf("%d gateway connection ended warnings after %d requests of GET /gateway/bot, want %d", warns, n, n-1)
				}
			})
		})
	}
}

func TestRunBacksOffWhenTheTokenCannotBeObtained(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		var mu sync.Mutex
		var requested []time.Time // 启动之后每次获取 access token 的时间
		h.api.token = func(int) string {
			mu.Lock()
			requested = append(requested, time.Now())
			mu.Unlock()
			return `{"code":100016,"message":"invalid appsecret"}`
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := h.run(ctx)
		sc := h.srv.ready(t)
		time.Sleep(2*time.Hour + time.Second)
		sc.drop()
		dropped := time.Now()
		time.Sleep(10 * time.Second)
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("Run = %v while the token cannot be obtained, want it to keep trying", err)
		case <-h.srv.conns:
			t.Fatal("Run connected without an access token")
		default:
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		times := append([]time.Time{dropped}, requested...)
		mu.Unlock()
		if len(times) < 4 {
			t.Fatalf("access token requested %d times in 10s after the disconnection, want at least 3", len(times)-1)
		}
		for i, limit := range []time.Duration{1, 2, 4} {
			limit *= time.Second
			if d := times[i+1].Sub(times[i]); d < limit/2 || d > limit {
				t.Fatalf("wait %d was %v, want %v to %v", i+1, d, limit/2, limit)
			}
		}
		warns := h.logs.find(slog.LevelWarn, "get gateway address failed")
		if len(warns) != len(times)-1 {
			t.Fatalf("%d get gateway address failed warnings, want one for each of the %d attempts", len(warns), len(times)-1)
		}
		for _, w := range warns {
			if !strings.Contains(w.attrs["err"], "gateway: get gateway address: ") || !strings.Contains(w.attrs["err"], "invalid appsecret") {
				t.Fatalf("warning err = %q, want the token error", w.attrs["err"])
			}
		}
	})
}

func TestRunConnectsEveryShard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.api.gatewayBot = respond(
			gatewayBotJSON(3, `{"total":1000,"remaining":1000,"reset_after":0,"max_concurrency":2}`),
		)
		stop := h.start()
		var shards []string
		var times []time.Time
		for range 3 {
			_, d := h.srv.identify(t)
			shards = append(shards, fmt.Sprint(d.Shard))
			times = append(times, time.Now())
		}
		slices.Sort(shards)
		if want := []string{"[0 3]", "[1 3]", "[2 3]"}; !slices.Equal(shards, want) {
			t.Fatalf("identified shards %v, want %v", shards, want)
		}
		for i := 1; i < len(times); i++ {
			if d := times[i].Sub(times[i-1]); d != 2500*time.Millisecond {
				t.Fatalf("identify %d came %v after the previous one, want 2.5s", i, d)
			}
		}
		stop()
	})
}

func TestRunStopsAllShardsOnError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.api.gatewayBot = respond(gatewayBotJSON(2, ""))
		done := h.run(t.Context())
		var conns []*serverConn
		var shards []int // conns 里每条连接的网关分片编号，两个网关分片谁先连上不一定
		for range 2 {
			sc, d := h.srv.identify(t)
			sc.send(t, fmt.Sprintf(`{"op":0,"s":1,"t":"READY","d":{"session_id":"session-%d"}}`, d.Shard[0]))
			conns = append(conns, sc)
			shards = append(shards, d.Shard[0])
		}
		conns[0].sendClose(t, 4013, "")
		err := <-done
		var ce *CloseError
		if !errors.As(err, &ce) || ce.Code != 4013 {
			t.Fatalf("Run = %v, want the 4013 close error", err)
		}
		conns[1].waitClosed()
		saved := func(shard int) stored { return stored{shard, 2, savedAt(fmt.Sprintf("session-%d", shard), 1)} }
		want := []stored{saved(shards[0]), saved(shards[1]), saved(shards[1])}
		saves := h.store.saved()
		for _, s := range [][]stored{want, saves} {
			slices.SortFunc(s, func(a, b stored) int { return a.shard - b.shard })
		}
		if !slices.Equal(saves, want) {
			t.Fatalf("saves = %+v, want %+v", saves, want)
		}
	})
}
