package storetest

import (
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/DiheMoe/ZerinoBot/store"
)

const (
	shortTTL   = 100 * time.Millisecond
	expiryWait = 300 * time.Millisecond
)

// Run 对 newStore 返回的空 [store.Store] 运行全部契约测试（TTL 用例使用真实时间）。
func Run(t *testing.T, newStore func(t *testing.T) store.Store) {
	t.Run("GetMissing", func(t *testing.T) {
		s := newStore(t)
		if _, err := s.Get(t.Context(), "missing"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("Get(missing) error = %v, want ErrNotFound", err)
		}
	})

	t.Run("SetThenGet", func(t *testing.T) {
		s := newStore(t)
		ctx := t.Context()
		val := []byte("v1")
		if err := s.Set(ctx, "k", val, 0); err != nil {
			t.Fatal(err)
		}
		val[0] = 'x'
		got, err := s.Get(ctx, "k")
		if err != nil || string(got) != "v1" {
			t.Fatalf("Get = %q, %v, want v1", got, err)
		}
		got[0] = 'y'
		if again, _ := s.Get(ctx, "k"); string(again) != "v1" {
			t.Fatalf("modifying the returned slice changed the stored value to %q", again)
		}
		if err := s.Set(ctx, "k", []byte("v2"), 0); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.Get(ctx, "k"); string(got) != "v2" {
			t.Fatalf("Get after overwrite = %q, want v2", got)
		}
	})

	t.Run("SetNX", func(t *testing.T) {
		s := newStore(t)
		ctx := t.Context()
		ok, err := s.SetNX(ctx, "k", []byte("first"), 0)
		if err != nil || !ok {
			t.Fatalf("first SetNX = %v, %v, want true", ok, err)
		}
		ok, err = s.SetNX(ctx, "k", []byte("second"), 0)
		if err != nil || ok {
			t.Fatalf("second SetNX = %v, %v, want false", ok, err)
		}
		if got, _ := s.Get(ctx, "k"); string(got) != "first" {
			t.Fatalf("value after failed SetNX = %q, want first", got)
		}
	})

	t.Run("CompareAndSwap", func(t *testing.T) {
		s := newStore(t)
		ctx := t.Context()
		ok, err := s.CompareAndSwap(ctx, "k", nil, []byte("a"), 0)
		mustSwap(t, ok, err, true, "create a missing key")
		ok, err = s.CompareAndSwap(ctx, "k", nil, []byte("b"), 0)
		mustSwap(t, ok, err, false, "create an existing key")
		ok, err = s.CompareAndSwap(ctx, "k", []byte("x"), []byte("b"), 0)
		mustSwap(t, ok, err, false, "swap with a wrong old value")
		ok, err = s.CompareAndSwap(ctx, "k", []byte("a"), []byte("b"), 0)
		mustSwap(t, ok, err, true, "swap with the right old value")
		if got, _ := s.Get(ctx, "k"); string(got) != "b" {
			t.Fatalf("value after swap = %q, want b", got)
		}
		ok, err = s.CompareAndSwap(ctx, "k", []byte("b"), nil, 0)
		mustSwap(t, ok, err, true, "delete")
		if _, err := s.Get(ctx, "k"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("Get after delete error = %v, want ErrNotFound", err)
		}
		ok, err = s.CompareAndSwap(ctx, "missing", []byte("a"), []byte("b"), 0)
		mustSwap(t, ok, err, false, "swap a missing key with an old value")
	})

	t.Run("EmptyValue", func(t *testing.T) {
		s := newStore(t)
		ctx := t.Context()
		for i, val := range [][]byte{nil, {}} {
			key := "k" + strconv.Itoa(i)
			if err := s.Set(ctx, key, val, 0); err != nil {
				t.Fatal(err)
			}
			got, err := s.Get(ctx, key)
			if err != nil || got == nil || len(got) != 0 {
				t.Fatalf("Get after Set(%#v) = %#v, %v, want a non-nil empty value", val, got, err)
			}
			// 读出的值须能直接作为 oldVal，nil 会被当作要求 key 不存在。
			ok, err := s.CompareAndSwap(ctx, key, got, []byte("x"), 0)
			mustSwap(t, ok, err, true, "swap an empty value read with Get")
		}
		if ok, err := s.SetNX(ctx, "nx", nil, 0); err != nil || !ok {
			t.Fatalf("SetNX(nil) = %v, %v, want true", ok, err)
		}
		if got, err := s.Get(ctx, "nx"); err != nil || got == nil {
			t.Fatalf("Get after SetNX(nil) = %#v, %v, want a non-nil empty value", got, err)
		}
	})

	t.Run("Delete", func(t *testing.T) {
		s := newStore(t)
		ctx := t.Context()
		if err := s.Set(ctx, "k", []byte("v"), 0); err != nil {
			t.Fatal(err)
		}
		if err := s.Delete(ctx, "k"); err != nil {
			t.Fatalf("Delete = %v, want nil", err)
		}
		if _, err := s.Get(ctx, "k"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("Get after Delete error = %v, want ErrNotFound", err)
		}
		if ok, err := s.SetNX(ctx, "k", []byte("again"), 0); err != nil || !ok {
			t.Fatalf("SetNX after Delete = %v, %v, want true", ok, err)
		}
	})

	t.Run("DeleteMissing", func(t *testing.T) {
		s := newStore(t)
		if err := s.Delete(t.Context(), "missing"); err != nil {
			t.Fatalf("Delete(missing) = %v, want nil", err)
		}
	})

	// 只是把 key 藏起来、旧值还留在原处的实现，会让 CompareAndSwap 用旧值把删掉的 key 改回来。
	t.Run("CompareAndSwapAfterDelete", func(t *testing.T) {
		s := newStore(t)
		ctx := t.Context()
		if err := s.Set(ctx, "k", []byte("a"), 0); err != nil {
			t.Fatal(err)
		}
		if err := s.Delete(ctx, "k"); err != nil {
			t.Fatal(err)
		}
		ok, err := s.CompareAndSwap(ctx, "k", []byte("a"), []byte("b"), 0)
		mustSwap(t, ok, err, false, "swap a deleted key with its old value")
	})

	t.Run("Expiry", func(t *testing.T) {
		s := newStore(t)
		ctx := t.Context()
		if err := s.Set(ctx, "short", []byte("v"), shortTTL); err != nil {
			t.Fatal(err)
		}
		if err := s.Set(ctx, "forever", []byte("v"), 0); err != nil {
			t.Fatal(err)
		}
		// 这里用 -1，因为 go-redis 把过期时间 -1 当作保留原来的过期时间，而任何负数的 ttl 都必须清掉原来的过期时间。
		if err := s.Set(ctx, "cleared", []byte("v"), shortTTL); err != nil {
			t.Fatal(err)
		}
		if err := s.Set(ctx, "cleared", []byte("v"), -1); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.SetNX(ctx, "nx", []byte("v"), shortTTL); err != nil || !ok {
			t.Fatalf("SetNX = %v, %v, want true", ok, err)
		}
		if ok, err := s.CompareAndSwap(ctx, "cas", nil, []byte("v"), shortTTL); err != nil || !ok {
			t.Fatalf("CompareAndSwap = %v, %v, want true", ok, err)
		}
		if err := s.Set(ctx, "cas-cleared", []byte("v"), shortTTL); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.CompareAndSwap(ctx, "cas-cleared", []byte("v"), []byte("w"), 0); err != nil || !ok {
			t.Fatalf("CompareAndSwap(cas-cleared) = %v, %v, want true", ok, err)
		}
		if err := s.Set(ctx, "cas-expiring", []byte("v"), 0); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.CompareAndSwap(ctx, "cas-expiring", []byte("v"), []byte("w"), shortTTL); err != nil || !ok {
			t.Fatalf("CompareAndSwap(cas-expiring) = %v, %v, want true", ok, err)
		}
		if err := s.Set(ctx, "stale", []byte("v"), shortTTL); err != nil {
			t.Fatal(err)
		}
		if err := s.Set(ctx, "stale-delete", []byte("v"), shortTTL); err != nil {
			t.Fatal(err)
		}

		time.Sleep(expiryWait)

		// 调用方在过期前 Get 到的值，过期后再用来做 CompareAndSwap 不能成功，否则一个已经作废的状态会被续上。
		// 须在其他读取之前做，以免实现在读取时顺带删掉过期的键而掩盖 CompareAndSwap 本身的问题。
		if ok, err := s.CompareAndSwap(ctx, "stale", []byte("v"), []byte("w"), 0); err != nil || ok {
			t.Errorf("CompareAndSwap(stale) with its value before expiry = %v, %v, want false", ok, err)
		}
		// 按旧值删除也一样：调用方常凭返回 true 断定是自己结束了这个状态（例如运行退出回调），对过期的键返回 true 会让它多结束一次。
		if ok, err := s.CompareAndSwap(ctx, "stale-delete", []byte("v"), nil, 0); err != nil || ok {
			t.Errorf("CompareAndSwap(stale-delete) deleting with its value before expiry = %v, %v, want false", ok, err)
		}
		if _, err := s.Get(ctx, "stale"); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Get(stale) after a CompareAndSwap with its old value error = %v, want ErrNotFound", err)
		}
		// 反方向：过期的键不能被当作还存在。
		if ok, err := s.CompareAndSwap(ctx, "stale", nil, []byte("w"), 0); err != nil || !ok {
			t.Errorf("CompareAndSwap(stale) requiring the expired key to be absent = %v, %v, want true", ok, err)
		}
		if got, err := s.Get(ctx, "stale"); err != nil || string(got) != "w" {
			t.Errorf("Get(stale) after recreating it = %q, %v, want w", got, err)
		}

		for _, key := range []string{"short", "nx", "cas", "cas-expiring"} {
			if _, err := s.Get(ctx, key); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("Get(%s) after its ttl error = %v, want ErrNotFound", key, err)
			}
		}
		for _, key := range []string{"forever", "cleared", "cas-cleared"} {
			if _, err := s.Get(ctx, key); err != nil {
				t.Errorf("Get(%s) error = %v, want nil", key, err)
			}
		}
		if ok, err := s.SetNX(ctx, "nx", []byte("again"), 0); err != nil || !ok {
			t.Errorf("SetNX on an expired key = %v, %v, want true", ok, err)
		}
	})

	t.Run("ConcurrentSetNX", func(t *testing.T) {
		s := newStore(t)
		ctx := t.Context()
		var mu sync.Mutex
		winners := 0
		var wg sync.WaitGroup
		for range 50 {
			wg.Go(func() {
				ok, err := s.SetNX(ctx, "k", []byte("v"), time.Minute)
				if err != nil {
					t.Error(err)
					return
				}
				if ok {
					mu.Lock()
					winners++
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		if winners != 1 {
			t.Fatalf("%d concurrent SetNX calls succeeded, want exactly 1", winners)
		}
	})

	// CompareAndSwap 不是原子操作的实现，同时调用时不一定每一轮都出错，所以这里重复 10 轮。
	t.Run("ConcurrentCompareAndSwap", func(t *testing.T) {
		s := newStore(t)
		ctx := t.Context()
		for round := range 10 {
			old := "old" + strconv.Itoa(round)
			if err := s.Set(ctx, "k", []byte(old), time.Minute); err != nil {
				t.Fatal(err)
			}
			winners := swapConcurrently(t, s, "k", old, 50)
			if len(winners) != 1 {
				t.Fatalf("round %d: %d concurrent CompareAndSwap calls succeeded, want exactly 1", round, len(winners))
			}
			if got, err := s.Get(ctx, "k"); err != nil || string(got) != winners[0] {
				t.Fatalf("round %d: Get after the swaps = %q, %v, want %q written by the only successful call", round, got, err, winners[0])
			}
		}
	})
}

func swapConcurrently(t *testing.T, s store.Store, key, old string, n int) []string {
	t.Helper()
	var mu sync.Mutex
	var winners []string
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Go(func() {
			<-start
			val := old + "-new" + strconv.Itoa(i)
			ok, err := s.CompareAndSwap(t.Context(), key, []byte(old), []byte(val), time.Minute)
			if err != nil {
				t.Error(err)
				return
			}
			if ok {
				mu.Lock()
				winners = append(winners, val)
				mu.Unlock()
			}
		})
	}
	close(start)
	wg.Wait()
	return winners
}

func mustSwap(t *testing.T, ok bool, err error, want bool, what string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	if ok != want {
		t.Fatalf("%s: swapped = %v, want %v", what, ok, want)
	}
}
