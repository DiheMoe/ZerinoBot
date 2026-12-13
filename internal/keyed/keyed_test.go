package keyed_test

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go.uber.org/goleak"

	"github.com/DiheMoe/ZerinoBot/internal/keyed"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func TestSameKeyRunsInSubmitOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := keyed.New(4, 10)
		defer e.Close()
		var mu sync.Mutex
		var order []int
		running, maxRunning := 0, 0
		for i := range 5 {
			err := e.Submit("k", func() {
				mu.Lock()
				running++
				maxRunning = max(maxRunning, running)
				mu.Unlock()
				time.Sleep(time.Millisecond)
				mu.Lock()
				running--
				order = append(order, i)
				mu.Unlock()
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := e.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(order, []int{0, 1, 2, 3, 4}) {
			t.Fatalf("order = %v, want [0 1 2 3 4]", order)
		}
		if maxRunning != 1 {
			t.Fatalf("%d tasks of the same key ran at the same time, want 1", maxRunning)
		}
	})
}

func TestKeysTakeTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := keyed.New(1, 10)
		defer e.Close()
		release := make(chan struct{})
		var mu sync.Mutex
		var order []string
		record := func(name string) func() {
			return func() {
				mu.Lock()
				order = append(order, name)
				mu.Unlock()
			}
		}
		if err := e.Submit("a", func() { <-release; record("a1")() }); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		for _, s := range []struct{ key, name string }{{"a", "a2"}, {"a", "a3"}, {"b", "b1"}} {
			if err := e.Submit(s.key, record(s.name)); err != nil {
				t.Fatal(err)
			}
		}
		close(release)
		if err := e.Wait(t.Context()); err != nil {
			t.Fatal(err)
		}
		if want := []string{"a1", "b1", "a2", "a3"}; !slices.Equal(order, want) {
			t.Fatalf("order = %v, want %v", order, want)
		}
	})
}

func TestGoexitInTaskReleasesKeyAndSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := keyed.New(1, 10)
		defer e.Close()
		release := make(chan struct{})
		var mu sync.Mutex
		var ran []string
		record := func(name string) func() {
			return func() {
				mu.Lock()
				ran = append(ran, name)
				mu.Unlock()
			}
		}
		if err := e.Submit("a", func() { <-release; runtime.Goexit() }); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		for _, s := range []struct{ key, name string }{{"a", "a2"}, {"b", "b1"}} {
			if err := e.Submit(s.key, record(s.name)); err != nil {
				t.Fatal(err)
			}
		}
		close(release)
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		if err := e.Wait(ctx); err != nil {
			t.Fatalf("Wait after a task called Goexit: %v", err)
		}
		if err := e.Submit("c", record("c1")); err != nil {
			t.Fatal(err)
		}
		if err := e.Wait(ctx); err != nil {
			t.Fatalf("Wait for a task submitted after the Goexit: %v", err)
		}
		slices.Sort(ran)
		if want := []string{"a2", "b1", "c1"}; !slices.Equal(ran, want) {
			t.Fatalf("ran %v, want %v", ran, want)
		}
	})
}

func BenchmarkSubmit(b *testing.B) {
	e := keyed.New(64, 1024)
	defer e.Close()
	b.ReportAllocs()
	for i := range b.N {
		key := strconv.Itoa(i % 1024)
		for errors.Is(e.Submit(key, func() {}), keyed.ErrFull) {
			time.Sleep(time.Microsecond)
		}
	}
	if err := e.Wait(context.Background()); err != nil {
		b.Fatal(err)
	}
}
