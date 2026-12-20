package zerino

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/message"
	"github.com/DiheMoe/ZerinoBot/store"
)

// seqAreaStore 记下 msgseq 区域写入时的 ttl，err 不为 nil 时这个区域的读写都失败，其余区域照常使用 Store。
type seqAreaStore struct {
	store.Store
	err  error
	ttls *recorder[time.Duration]
}

func isSeqKey(key string) bool { return strings.Contains(key, ":"+msgseqArea+":") }

func (s seqAreaStore) Get(ctx context.Context, key string) ([]byte, error) {
	if isSeqKey(key) && s.err != nil {
		return nil, s.err
	}
	return s.Store.Get(ctx, key)
}

func (s seqAreaStore) CompareAndSwap(ctx context.Context, key string, oldVal, newVal []byte, ttl time.Duration) (bool, error) {
	if isSeqKey(key) {
		if s.err != nil {
			return false, s.err
		}
		if s.ttls != nil {
			s.ttls.add(ttl)
		}
	}
	return s.Store.CompareAndSwap(ctx, key, oldVal, newVal, ttl)
}

func sentSeqs(t *testing.T, f *fakeAPI) []int64 {
	t.Helper()
	var seqs []int64
	for _, call := range f.recorded() {
		_, after, ok := strings.Cut(call.Body, `"msg_seq":`)
		if !ok {
			t.Fatalf("API call %+v has no msg_seq", call)
		}
		n, err := strconv.ParseInt(strings.TrimSuffix(after, "}"), 10, 64)
		if err != nil {
			t.Fatalf("API call %+v: %v", call, err)
		}
		seqs = append(seqs, n)
	}
	return seqs
}

func TestSeqsAreSharedByCtxAndBot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var ttls recorder[time.Duration]
		b, f := newTestBot(WithStore(seqAreaStore{Store: store.NewMemory(), ttls: &ttls}))
		var errs recorder[error]
		b.OnCommand("ask").Handle(func(c *Ctx) error {
			// 超过 Ctx 一次预留的个数，用完以后再预留一段。
			for i := range ctxSeqBlock + 2 {
				errs.add(c.Reply(strconv.Itoa(i)))
			}
			return nil
		})
		runOne(t, b, groupMsg("1", "m1", "ask"))
		noErrors(t, &errs)

		ctx, group := t.Context(), event.Chat{GroupOpenID: "g1"}
		reply := func(seq int64) {
			t.Helper()
			if _, err := b.ReplyMessage(ctx, group, "msg-1", seq, message.Text("later")); err != nil {
				t.Fatalf("ReplyMessage(seq %d) = %v", seq, err)
			}
		}
		reply(0)
		first, err := b.ReserveSeqs(ctx, "msg-1", 3)
		if want := int64(2*ctxSeqBlock + 2); err != nil || first != want {
			t.Fatalf("ReserveSeqs = %d, %v, want %d after the two blocks of the handler and one reply", first, err, want)
		}
		reply(100)
		reply(0)
		want := []int64{1, 2, 3, 4, 5, 6, 7, 11, 100, 15}
		if got := sentSeqs(t, f); !slices.Equal(got, want) {
			t.Fatalf("msg_seq of the replies = %v, want %v", got, want)
		}
		if got := ttls.all(); len(got) == 0 || slices.ContainsFunc(got, func(d time.Duration) bool { return d <= 0 }) {
			t.Fatalf("counter written with ttls %v, want every write to expire", got)
		}
	})
}

func TestSeqsAreSharedAcrossBots(t *testing.T) {
	shared := store.NewMemory()
	bots := make([]*Bot, 2)
	for i := range bots {
		bots[i], _ = newTestBot(WithStore(shared))
	}
	var mu sync.Mutex
	used := make(map[int64]bool)
	var wg sync.WaitGroup
	for i := range 40 {
		b, n := bots[i%2], 1+i%3
		wg.Go(func() {
			first, err := b.ReserveSeqs(t.Context(), "msg-1", n)
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for seq := first; seq < first+int64(n); seq++ {
				if used[seq] {
					t.Errorf("msg_seq %d reserved twice", seq)
				}
				used[seq] = true
			}
		})
	}
	wg.Wait()
	if first, err := bots[0].ReserveSeqs(t.Context(), "msg-2", 1); err != nil || first != 1 {
		t.Errorf("ReserveSeqs on another message = %d, %v, want 1", first, err)
	}
}

func TestSeqStoreFailureStopsReplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		down := errors.New("store down")
		b, f := newTestBot(WithStore(seqAreaStore{Store: store.NewMemory(), err: down}))
		var errs recorder[error]
		b.OnCommand("ask").Handle(func(c *Ctx) error {
			errs.add(c.Reply("a"))
			return nil
		})
		runOne(t, b, groupMsg("1", "m1", "ask"))
		if got := errs.all(); len(got) != 1 || !errors.Is(got[0], down) {
			t.Fatalf("Ctx.Reply errors = %v, want one wrapping the store error", got)
		}
		ctx, group := t.Context(), event.Chat{GroupOpenID: "g1"}
		if _, err := b.ReplyMessage(ctx, group, "msg-1", 0, message.Text("b")); !errors.Is(err, down) {
			t.Errorf("ReplyMessage(seq 0) error = %v, want the store error", err)
		}
		if _, err := b.ReserveSeqs(ctx, "msg-1", 1); !errors.Is(err, down) {
			t.Errorf("ReserveSeqs error = %v, want the store error", err)
		}
		if _, err := b.ReplyMessage(ctx, group, "msg-1", 7, message.Text("c")); err != nil {
			t.Errorf("ReplyMessage(seq 7) error = %v, want nil since it does not need the store", err)
		}
		checkCalls(t, f, []apiCall{{"POST", "/v2/groups/g1/messages", `{"msg_type":0,"content":"c","msg_id":"msg-1","msg_seq":7}`}})
	})
}
