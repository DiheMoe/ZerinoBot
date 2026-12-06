package zerino

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/message"
	"github.com/DiheMoe/ZerinoBot/store"
)

func TestConcurrentDuplicatesAcrossInstancesAreRepliedOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		shared := store.NewMemory()
		var bots []*Bot
		var fakes []*fakeAPI
		for range 3 {
			b, f := newTestBot(WithStore(shared))
			b.OnCommand("ping").Handle(func(c *Ctx) error { return c.Reply("pong") })
			start(t, b)
			bots = append(bots, b)
			fakes = append(fakes, f)
		}

		p := groupMsg("1", "m1", "ping")
		var wg sync.WaitGroup
		for _, b := range bots {
			for range 2 {
				wg.Go(func() {
					if err := b.Dispatch(t.Context(), p); err != nil {
						t.Errorf("Dispatch = %v", err)
					}
				})
			}
		}
		wg.Wait()
		synctest.Wait()
		for _, b := range bots {
			stop(t, b)
		}

		var sent []apiCall
		for _, f := range fakes {
			sent = append(sent, f.recorded()...)
		}
		want := apiCall{"POST", "/v2/groups/g1/messages", `{"msg_type":0,"content":"pong","msg_id":"msg-1","msg_seq":1}`}
		if len(sent) != 1 || sent[0] != want {
			t.Fatalf("API calls = %+v, want exactly one reply %+v", sent, want)
		}
	})
}

func TestClaimOnceAcrossInstances(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		shared := store.NewMemory()
		first, _ := newTestBot(WithStore(shared))
		second, _ := newTestBot(WithStore(shared))
		other, _ := newAppBot("other", WithStore(shared))
		const every = time.Hour
		beijing := time.FixedZone("UTC+8", 8*60*60)
		at := func(hour, minute, second int, loc *time.Location) time.Time {
			return time.Date(2026, 12, 4, hour, minute, second, 0, loc)
		}
		steps := []struct {
			name  string
			after time.Duration // 距离第一步的时间
			b     *Bot
			tick  time.Time
			want  bool
		}{
			{"first instance", 0, first, at(10, 0, 59, time.UTC), true},
			{"second instance in the next minute", 0, second, at(10, 1, 1, time.UTC), false},
			{"second instance in another time zone", 0, second, at(18, 0, 59, beijing), false},
			{"another app", 0, other, at(10, 0, 59, time.UTC), true},
			{"next hour", 0, second, at(11, 0, 1, time.UTC), true},
			{"a slow clock just before two intervals", 2*every - time.Second, second, at(10, 59, 59, time.UTC), false},
			{"the claim expires after two intervals", 2 * every, second, at(10, 59, 59, time.UTC), true},
		}
		start := time.Now()
		for _, s := range steps {
			time.Sleep(time.Until(start.Add(s.after)))
			got, err := s.b.ClaimOnce(t.Context(), "remind", s.tick, every)
			if err != nil || got != s.want {
				t.Fatalf("%s: ClaimOnce = %v, %v, want %v", s.name, got, err, s.want)
			}
		}
	})
}

func TestTriggeredMessagesAcrossInstances(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		shared := &disconnectStore{Store: store.NewMemory()}
		handling, f := newTestBot(WithStore(shared), WithTriggeredMessages(), WithHandlerTimeout(time.Second))
		f.hook = func(_ context.Context, call apiCall) error {
			if strings.Contains(call.Body, `"content":"b"`) {
				time.Sleep(2 * time.Second)
			}
			return nil
		}
		var sent recorder[[]api.SentMessage]
		handling.OnCommand("ask").Handle(func(c *Ctx) error {
			if err := c.Reply("a"); err != nil {
				return err
			}
			if _, err := c.SendProactive(message.Text("b")); err != nil {
				return err
			}
			sent.add(c.SentMessages())
			return nil
		})
		runOne(t, handling, groupMsg("1", "m1", "ask"))
		if got := sent.all(); len(got) != 1 || len(got[0]) != 2 {
			t.Fatalf("SentMessages in the handler = %+v, want two messages", got)
		}
		want := sent.all()[0]

		other, _ := newTestBot(WithStore(shared), WithTriggeredMessages())
		got, err := other.TriggeredMessages(t.Context(), "msg-1")
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("TriggeredMessages on another instance = %+v, %v, want %+v", got, err, want)
		}
		off, _ := newTestBot(WithStore(shared))
		if got, err := off.TriggeredMessages(t.Context(), "msg-1"); err == nil {
			t.Fatalf("TriggeredMessages without WithTriggeredMessages = %+v, nil, want an error", got)
		}
	})
}

type interleavedStore struct {
	store.Store
	before  func()
	started atomic.Bool
}

func (s *interleavedStore) CompareAndSwap(ctx context.Context, key string, oldVal, newVal []byte, ttl time.Duration) (bool, error) {
	if s.started.CompareAndSwap(false, true) {
		s.before()
	}
	return s.Store.CompareAndSwap(ctx, key, oldVal, newVal, ttl)
}

func TestTriggeredMessagesKeepConcurrentRecords(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &interleavedStore{Store: store.NewMemory()}
		b, _ := newTestBot(WithStore(s), WithTriggeredMessages())
		concurrent := api.SentMessage{ID: "concurrent"}
		s.before = func() {
			if err := b.recordTriggered(t.Context(), "msg-1", concurrent); err != nil {
				t.Error(err)
			}
		}
		b.OnCommand("ask").Handle(func(c *Ctx) error { return c.Reply("a") })
		runOne(t, b, groupMsg("1", "m1", "ask"))
		got, err := b.TriggeredMessages(t.Context(), "msg-1")
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, m := range got {
			ids = append(ids, m.ID)
		}
		if want := []string{"concurrent", "sent-1"}; !slices.Equal(ids, want) {
			t.Fatalf("recorded message IDs = %v, want %v", ids, want)
		}
	})
}

func TestTriggeredRecordsKeepTheirStoredFormat(t *testing.T) {
	// 钉死原始 Store 记录格式，修改格式须同时更换 key 写法。
	b, _ := newTestBot()
	at := time.Date(2026, 12, 6, 8, 30, 0, 0, time.UTC)
	for _, m := range []api.SentMessage{{ID: "m1", Timestamp: api.Time{Time: at}, MsgIdx: "REFIDX_1"}, {ID: "m2"}} {
		if err := b.recordTriggered(t.Context(), "msg-1", m); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := b.triggeredStore.Get(t.Context(), "msg-1")
	want := `[{"id":"m1","timestamp":"2026-12-06T08:30:00Z","msg_idx":"REFIDX_1"},{"id":"m2"}]`
	if err != nil || string(raw) != want {
		t.Fatalf("stored record = %s, %v, want %s", raw, err, want)
	}
}
