package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DiheMoe/ZerinoBot/event"
)

func TestIdentifyReadyAndEvents(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		stop := h.startConnect(h.g.newShard(1, 2))
		sc := h.srv.hello(t)
		id := sc.expect(t, opIdentify)
		start := time.Now()
		wantIdentify := fmt.Sprintf(
			`{"token":"QQBot %s","intents":100663296,"shard":[1,2],"properties":{"$browser":"zerino","$device":"zerino","$os":%q}}`,
			testToken,
			runtime.GOOS,
		)
		if string(id.D) != wantIdentify {
			t.Fatalf("identify d = %s\nwant %s", id.D, wantIdentify)
		}

		sc.send(t, golden(t, "ready.json"))
		sc.dispatch(t, 2, "GROUP_AT_MESSAGE_CREATE", "GROUP_AT_MESSAGE_CREATE:e1",
			`{"id":"msg-1","content":" hi","timestamp":"2026-12-02T10:00:00+08:00","group_openid":"G1","author":{"member_openid":"M1"}}`)
		sc.message(t, 3, "msg-2")
		synctest.Wait()
		var got []string
		for _, ev := range h.handled() {
			m, _ := event.MessageOf(ev)
			got = append(got, ev.ID()+" "+ev.Type()+" "+m.Content)
		}
		slices.Sort(got)
		want := []string{"C2C_MESSAGE_CREATE:msg-2 C2C_MESSAGE_CREATE 你好", "GROUP_AT_MESSAGE_CREATE:e1 GROUP_AT_MESSAGE_CREATE  hi"}
		if !slices.Equal(got, want) {
			t.Fatalf("handled %q, want %q", got, want)
		}
		wantSaves := []stored{{1, 2, savedAt(readySessionID, 1)}}
		if saves := h.store.saved(); !slices.Equal(saves, wantSaves) {
			t.Fatalf("saves after READY = %+v, want %+v", saves, wantSaves)
		}

		time.Sleep(45 * time.Second)
		synctest.Wait()
		time.Sleep(45 * time.Second)
		synctest.Wait()
		wantBeats := []beat{{start.Add(45 * time.Second), "3"}, {start.Add(90 * time.Second), "3"}}
		if beats := h.srv.heartbeats(); !slices.Equal(beats, wantBeats) {
			t.Fatalf("heartbeats = %v, want %v", beats, wantBeats)
		}
		seq3 := stored{1, 2, savedAt(readySessionID, 3)}
		wantSaves = append(wantSaves, seq3, seq3)
		if saves := h.store.saved(); !slices.Equal(saves, wantSaves) {
			t.Fatalf("saves after heartbeats = %+v, want %+v", saves, wantSaves)
		}

		if res := stop(); !res.stable || !errors.Is(res.err, context.Canceled) {
			t.Fatalf("connect = %v, %v, want true and context.Canceled", res.stable, res.err)
		}
		sc.waitClosed()
		if len(h.logs.find(slog.LevelInfo, "gateway connected")) != 1 || len(h.logs.find(slog.LevelInfo, "gateway ready")) != 1 {
			t.Fatalf("logs = %v, want gateway connected and gateway ready", h.logs.all())
		}
		checkLogs(t, h.logs, readySessionID)
	})
}

type afterFuncCounter struct {
	context.Context
	done chan struct{}

	mu sync.Mutex
	n  int
}

func newAfterFuncCounter() *afterFuncCounter {
	return &afterFuncCounter{Context: context.Background(), done: make(chan struct{})}
}

// 不能返回 nil，否则 context 包跳过 AfterFunc 登记。
func (c *afterFuncCounter) Done() <-chan struct{} { return c.done }

func (c *afterFuncCounter) AfterFunc(func()) func() bool {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
	var once sync.Once
	return func() bool {
		stopped := false
		once.Do(func() {
			c.mu.Lock()
			c.n--
			c.mu.Unlock()
			stopped = true
		})
		return stopped
	}
}

func (c *afterFuncCounter) registered() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

func TestConnectionEndUnregistersFromCtx(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		ctx := newAfterFuncCounter()
		done := h.connect(ctx, h.g.newShard(0, 1))
		sc := h.srv.ready(t)
		synctest.Wait()
		if n := ctx.registered(); n == 0 {
			t.Fatal("nothing is registered on ctx during the connection, want the registrations of connect")
		}
		sc.send(t, `{"op":7}`)
		if res := <-done; !errors.Is(res.err, errReconnect) {
			t.Fatalf("connect error = %v, want errReconnect", res.err)
		}
		if n := ctx.registered(); n != 0 {
			t.Fatalf("%d functions are still registered on ctx after connect returned, want 0", n)
		}
	})
}

func TestSlowStoreKeepsTheConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.store.on("SetNX", func(ctx context.Context) error {
			select {
			case <-time.After(4 * time.Second):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		h.srv.noACK.Store(true)
		stop := h.startConnect(h.g.newShard(0, 1))
		sc := h.srv.ready(t)
		time.Sleep(44 * time.Second)
		for i := 2; i <= 5; i++ {
			sc.message(t, int64(i), fmt.Sprint("msg-", i))
		}
		sc.expect(t, opHeartbeat)
		sc.send(t, `{"op":11}`)
		h.srv.noACK.Store(false)
		time.Sleep(time.Minute)
		synctest.Wait()
		if n := len(h.handled()); n != 4 {
			t.Fatalf("handled %d events, want 4", n)
		}
		if res := stop(); !errors.Is(res.err, context.Canceled) {
			t.Fatalf("connect error = %v, want context.Canceled", res.err)
		}
	})
}

func TestDroppedMessagesKeepTheConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		stop := h.startConnect(h.g.newShard(0, 1))
		sc := h.srv.ready(t)
		sc.send(t, strings.Repeat("x", maxMessageSize+1))
		sc.send(t, `not json`)
		sc.send(t, `{"op":42}`)
		sc.message(t, 3, "msg-3")
		synctest.Wait()
		if got := h.handled(); len(got) != 1 || got[0].ID() != "C2C_MESSAGE_CREATE:msg-3" {
			t.Fatalf("handled %d events, want only msg-3", len(got))
		}
		if n := len(h.logs.find(slog.LevelError, "gateway message dropped")); n != 1 {
			t.Fatalf("%d gateway message dropped logs, want 1", n)
		}
		if n := len(h.logs.find(slog.LevelError, "undecodable event dropped")); n != 1 {
			t.Fatalf("%d undecodable event dropped logs, want 1", n)
		}
		stop()
	})
}

func TestEventIsDroppedWhenTheStoreStalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		stop := h.startConnect(h.g.newShard(0, 1))
		sc := h.srv.ready(t)
		h.store.on("SetNX", stuck)
		h.store.on("CompareAndSwap", stuck)
		sc.message(t, 2, "msg-2")
		time.Sleep(dispatchTimeout + 5*time.Second)
		synctest.Wait()
		h.store.on("SetNX", nil)
		h.store.on("CompareAndSwap", nil)
		time.Sleep(45 * time.Second)
		synctest.Wait()
		wantSaves := []stored{{0, 1, savedAt(readySessionID, 1)}, {0, 1, savedAt(readySessionID, 2)}}
		if saves := h.store.saved(); !slices.Equal(saves, wantSaves) {
			t.Fatalf("saves = %+v, want %+v", saves, wantSaves)
		}
		sc.message(t, 3, "msg-3")
		synctest.Wait()
		if got := h.handled(); len(got) != 1 || got[0].ID() != "C2C_MESSAGE_CREATE:msg-3" {
			t.Fatalf("handled %d events, want only msg-3", len(got))
		}
		logs := h.logs.find(slog.LevelError, "event dropped")
		if len(logs) != 1 || logs[0].attrs["event_id"] != "C2C_MESSAGE_CREATE:msg-2" || logs[0].attrs["event_type"] != "C2C_MESSAGE_CREATE" {
			t.Fatalf("event dropped logs = %v", logs)
		}
		if res := stop(); !errors.Is(res.err, context.Canceled) {
			t.Fatalf("connect error = %v, want context.Canceled", res.err)
		}
	})
}

// 关停打断正在写去重标记的分发时，事件不算丢弃，保存的序号也不推进，恢复会话后平台会重推它。
func TestShutdownDuringDispatchKeepsTheEventForResume(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		stop := h.startConnect(h.g.newShard(0, 1))
		sc := h.srv.ready(t)
		h.store.on("SetNX", stuck)
		sc.message(t, 2, "msg-2")
		synctest.Wait()
		if res := stop(); !errors.Is(res.err, context.Canceled) {
			t.Fatalf("connect error = %v, want context.Canceled", res.err)
		}
		wantSaves := []stored{{0, 1, savedAt(readySessionID, 1)}, {0, 1, savedAt(readySessionID, 1)}}
		if saves := h.store.saved(); !slices.Equal(saves, wantSaves) {
			t.Fatalf("saves = %+v, want %+v", saves, wantSaves)
		}
		if logs := h.logs.find(slog.LevelError, "event dropped"); len(logs) != 0 {
			t.Fatalf("event dropped logs = %v, want none", logs)
		}
		if n := len(h.handled()); n != 0 {
			t.Fatalf("handled %d events, want 0", n)
		}
	})
}

type discardConn struct{}

func (discardConn) Read([]byte) (int, error)    { return 0, io.EOF }
func (discardConn) Write(p []byte) (int, error) { return len(p), nil }
func (discardConn) Close() error                { return nil }

func FuzzHandleMessage(f *testing.F) {
	for _, s := range []string{
		`{"op":10,"d":{"heartbeat_interval":45000}}`,
		`{"op":10,"d":{"heartbeat_interval":1}}`,
		`{"op":10,"d":{"heartbeat_interval":9223372036854775807}}`,
		`{"op":0,"s":1,"t":"READY","d":{"session_id":"s1"}}`,
		`{"op":0,"s":2002,"t":"RESUMED","d":""}`,
		`{"op":0,"s":2,"t":"C2C_MESSAGE_CREATE","id":"e","d":{"id":"m"}}`,
		`{"op":0,"t":""}`,
		`{"op":1}`,
		`{"op":7}`,
		`{"op":9,"d":false}`,
		`{"op":11}`,
		`null`,
		`[]`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, msg []byte) {
		if d, err := parseHello(msg); err == nil && (d < minHeartbeat || d > maxHeartbeat) {
			t.Fatalf("parseHello returned interval %v", d)
		}
		synctest.Test(t, func(t *testing.T) {
			h := newHarness(t)
			var readyAt time.Time
			_ = h.g.newShard(0, 1).handle(t.Context(), newConn(discardConn{}), msg, make(chan struct{}, 1), &readyAt)
			synctest.Wait()
			for _, ev := range h.handled() {
				if ev.Type() == "READY" || ev.Type() == "RESUMED" {
					t.Fatalf("dispatched %s", ev.Type())
				}
			}
			for _, r := range h.botLogs.find(slog.LevelError, "undecodable event dropped") {
				if strings.Contains(r.attrs["err"], "event: decode op") {
					t.Fatalf("dispatched a message that is not op 0: %s", r.attrs["err"])
				}
			}
		})
	})
}
