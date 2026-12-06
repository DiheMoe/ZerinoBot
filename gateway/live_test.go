//go:build live

// 需在开放平台后台将接收方式设为 WebSocket，运行：
//
//	QQ_APP_ID=... QQ_APP_SECRET=... go test -tags live -run TestLiveRun -timeout 21m -v ./gateway/
//
// 可通过 QQ_LIVE_CUT（默认 30s）设置断连时长，-timeout 需比其多 20 分钟以上。
// 看到日志提示 "send the bot one C2C message now" 时各发一条单聊消息。

package gateway

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/store"
)

type liveWrite struct {
	saved   *savedSession // 网关分片 0 保存的网关会话
	claimed string        // Bot 为一个事件写下的去重标记的 key
}

type liveRefusal struct {
	key        string // 写不进去的去重标记的 key
	sessionKey string // 失败之前网关分片 0 最后一次保存网关会话用的 key
	session    []byte // 那一次保存的网关会话
}

type liveStore struct {
	store.Store
	writes  chan liveWrite
	refused chan liveRefusal
	refuse  atomic.Pointer[string]

	mu         sync.Mutex
	sessionKey string // 网关分片 0 最后一次保存网关会话用的 key
	session    []byte // 那一次保存的网关会话
}

func (s *liveStore) Set(ctx context.Context, key string, val []byte, ttl time.Duration) error {
	err := s.Store.Set(ctx, key, val, ttl)
	if saved, ok := decodeSession(val); err == nil && ok && strings.Contains(key, ":gateway:0:") {
		s.mu.Lock()
		s.sessionKey, s.session = key, val
		s.mu.Unlock()
		s.writes <- liveWrite{saved: &saved}
	}
	return err
}

func (s *liveStore) SetNX(ctx context.Context, key string, val []byte, ttl time.Duration) (bool, error) {
	if p := s.refuse.Load(); p != nil && *p == key && s.refuse.CompareAndSwap(p, nil) {
		s.mu.Lock()
		r := liveRefusal{key: key, sessionKey: s.sessionKey, session: s.session}
		s.mu.Unlock()
		s.refused <- r
		return false, errors.New("store refused by the test")
	}
	ok, err := s.Store.SetNX(ctx, key, val, ttl)
	if err == nil && ok {
		s.writes <- liveWrite{claimed: key}
	}
	return ok, err
}

const liveWait = 3 * time.Minute

func waitFor[T any](ch chan T, ok func(T) bool) (T, bool) {
	timeout := time.After(liveWait)
	for {
		select {
		case v := <-ch:
			if ok(v) {
				return v, true
			}
		case <-timeout:
			var zero T
			return zero, false
		}
	}
}

func need[T any](t *testing.T, ch chan T, ok func(T) bool, failure string) T {
	t.Helper()
	v, found := waitFor(ch, ok)
	if !found {
		t.Fatal(failure)
	}
	return v
}

func liveCut(t *testing.T) time.Duration {
	v := os.Getenv("QQ_LIVE_CUT")
	if v == "" {
		return 30 * time.Second
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		t.Fatalf("QQ_LIVE_CUT = %q, want a positive duration such as 30s", v)
	}
	return d
}

func TestLiveRun(t *testing.T) {
	appID, secret := os.Getenv("QQ_APP_ID"), os.Getenv("QQ_APP_SECRET")
	if appID == "" || secret == "" {
		t.Skip("QQ_APP_ID and QQ_APP_SECRET are not set")
	}
	cut := liveCut(t)
	ctx, cancel := context.WithTimeout(t.Context(), cut+5*liveWait+time.Minute)
	defer cancel()
	dedupKey := func(msgID string) string { return "zerino:" + appID + ":dedup:" + msgID }
	st := &liveStore{Store: store.NewMemory(), writes: make(chan liveWrite, 256), refused: make(chan liveRefusal, 1)}
	var refuseNext atomic.Bool
	bot := zerino.New(appID, secret, zerino.WithStore(st), zerino.WithSessionKeyFunc(func(ev event.Event, def string) string {
		if m, ok := ev.(*event.C2CMessage); ok && refuseNext.CompareAndSwap(true, false) {
			key := dedupKey(m.MsgID)
			st.refuse.Store(&key)
		}
		return def
	}))
	var mu sync.Mutex
	handled := map[string]int{} // 每条单聊消息交给 handler 的次数
	msgs := make(chan event.Message, 256)
	zerino.On[*event.C2CMessage](bot).Handle(func(_ *zerino.Ctx, m *event.C2CMessage) error {
		mu.Lock()
		handled[m.MsgID]++
		mu.Unlock()
		msgs <- m.Message
		return nil
	})
	if err := bot.Start(ctx); err != nil {
		t.Fatal(err)
	}

	var connMu sync.Mutex
	var conn net.Conn
	down := false
	setDown := func(d bool) {
		connMu.Lock()
		defer connMu.Unlock()
		if down = d; d && conn != nil {
			_ = conn.Close()
		}
	}
	wsTransport := &http.Transport{TLSHandshakeTimeout: 10 * time.Second, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		nc, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, network, addr)
		connMu.Lock()
		defer connMu.Unlock()
		if err == nil && down {
			_ = nc.Close()
			return nil, errors.New("connection blocked by the test")
		}
		conn = nc
		return nc, err
	}}
	runCtx, stopRun := context.WithCancel(ctx)
	defer stopRun()
	done := make(chan error, 1)
	go func() { done <- Run(runCtx, bot, WithTransport(wsTransport)) }()

	isSave := func(w liveWrite) bool { return w.saved != nil }
	first := *need(t, st.writes, isSave, "no gateway session was saved, READY did not arrive").saved
	setDown(true)
	t.Logf("the connection is cut for %v, send the bot one C2C message now, before it comes back", cut)
	<-time.After(cut)
	last := first // 连接断开时最后保存的网关会话
	for len(st.writes) > 0 {
		if w := <-st.writes; w.saved != nil {
			last = *w.saved
		}
	}
	setDown(false)

	resumeFailed := "the Resume after a cut of " + cut.String() + " did not work. " +
		"Either the platform does not accept a Resume after so long, try a shorter QQ_LIVE_CUT, or the SDK has a defect"
	var replayed []string
	for {
		w := need(t, st.writes, func(liveWrite) bool { return true }, resumeFailed+": no gateway session was saved after the connection came back")
		if w.claimed != "" {
			replayed = append(replayed, w.claimed)
			continue
		}
		if w.saved.SessionID != first.SessionID {
			t.Fatal(resumeFailed + ": Run had to identify again")
		}
		if w.saved.Seq > last.Seq {
			break
		}
	}
	m1 := need(t, msgs, func(m event.Message) bool { return slices.Contains(replayed, dedupKey(m.MsgID)) },
		"no C2C message was replayed after the Resume. "+
			"Either no message was sent while the connection was down, or the platform sent RESUMED before it replayed the message: "+
			"the test counts a message as replayed only when its dedup marker was written before the gateway session was saved at RESUMED, "+
			"which assumes that the platform replays first and sends RESUMED after, as measured once")

	refuseNext.Store(true)
	t.Log("send the bot one more C2C message now")
	r := need(t, st.refused, func(liveRefusal) bool { return true }, "no second message arrived")
	stopRun()
	if err := <-done; err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	for len(st.writes) > 0 {
		<-st.writes
	}
	if err := st.Store.Set(ctx, r.sessionKey, r.session, sessionTTL); err != nil {
		t.Fatal(err)
	}
	go func() { done <- Run(ctx, bot, WithTransport(wsTransport)) }()
	if _, ok := waitFor(msgs, func(m event.Message) bool { return dedupKey(m.MsgID) == r.key }); ok {
		t.Error("after a Resume with a seq before the event the Bot refused, the platform pushed the event again, " +
			"so the inference in docs/measurements.md 11.9 item 23 is wrong and the rule in docs/design.md 9.6 that drops such events needs another look")
	} else {
		before, _ := decodeSession(r.session)
		resumed := false
		for len(st.writes) > 0 {
			if w := <-st.writes; w.saved != nil && w.saved.SessionID == before.SessionID {
				resumed = true
			}
		}
		if resumed {
			t.Log("after a Resume with a seq before the event the Bot refused, the platform did not push the event again, as docs/measurements.md 11.9 item 23 infers")
		} else {
			t.Error("the second Run did not resume the saved gateway session, so the test could not measure whether the platform pushes the refused event again")
		}
	}

	cancel()
	if err := <-done; err != nil {
		t.Errorf("Run = %v, want nil", err)
	}
	if err := bot.Shutdown(context.Background()); err != nil {
		t.Error(err)
	}
	// 关闭空闲连接，避免 TestMain 的 goleak 误报。
	http.DefaultTransport.(*http.Transport).CloseIdleConnections()
	wsTransport.CloseIdleConnections()
	mu.Lock()
	defer mu.Unlock()
	if n := handled[m1.MsgID]; n != 1 {
		t.Errorf("the message sent while the connection was down was handled %d times, want 1", n)
	}
}
