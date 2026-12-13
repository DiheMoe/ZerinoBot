package keyed

import (
	"math"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func (e *Executor) parkedWorkers() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.parked
}

func TestIdleWorkerIsReusedThenExitsAfterTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := New(4, 10)
		defer e.Close()
		ran := make(chan string, 1)
		submit := func(key string) {
			t.Helper()
			if err := e.Submit(key, func() { ran <- key }); err != nil {
				t.Fatal(err)
			}
			if got := <-ran; got != key {
				t.Fatalf("ran %q, want %q", got, key)
			}
			synctest.Wait()
		}

		submit("a")
		if n := e.parkedWorkers(); n != 1 {
			t.Fatalf("%d parked workers after the first task, want 1", n)
		}
		submit("b")
		if n := e.parkedWorkers(); n != 1 {
			t.Fatalf("%d parked workers after reusing one, want 1", n)
		}
		time.Sleep(parkTimeout)
		synctest.Wait()
		if n := e.parkedWorkers(); n != 0 {
			t.Fatalf("%d parked workers after the idle timeout, want 0", n)
		}
		submit("c")
	})
}

// 任务恰好在空闲 worker 超时的同一时刻提交时不能丢失。
func TestSubmitAtParkTimeoutIsNotLost(t *testing.T) {
	for _, offset := range []time.Duration{-time.Nanosecond, 0, time.Nanosecond} {
		synctest.Test(t, func(t *testing.T) {
			e := New(2, 10)
			defer e.Close()
			ran := make(chan struct{}, 8)
			for round := range 8 {
				if err := e.Submit("k", func() { ran <- struct{}{} }); err != nil {
					t.Fatal(err)
				}
				<-ran
				if round%2 == 0 {
					time.Sleep(parkTimeout + offset)
				}
			}
			if err := e.Wait(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCloseReleasesParkedWorkers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := New(8, 10)
		ran := make(chan struct{}, 8)
		block := make(chan struct{})
		for i := range 8 {
			if err := e.Submit(string(rune('a'+i)), func() { <-block; ran <- struct{}{} }); err != nil {
				t.Fatal(err)
			}
		}
		close(block)
		for range 8 {
			<-ran
		}
		synctest.Wait()
		if n := e.parkedWorkers(); n != 8 {
			t.Fatalf("%d parked workers, want 8", n)
		}
		e.Close()
		// 停着的 worker 若不退出，synctest.Test 返回时会报告死锁。
	})
}

// 多个 goroutine 同时提交、worker 反复停下和被唤醒时，每个任务都恰好执行一次。
func TestEveryTaskRunsExactlyOnce(t *testing.T) {
	e := New(64, 1<<16)
	defer e.Close()
	const producers, per = 4, 20000
	ran := make([]atomic.Int32, producers*per)
	var seq atomic.Int64
	var wg sync.WaitGroup
	for range producers {
		wg.Go(func() {
			for range per {
				id := seq.Add(1) - 1
				if err := e.Submit(strconv.FormatInt(id%64, 10), func() { ran[id].Add(1) }); err != nil {
					t.Error(err)
					return
				}
				if id%256 == 0 {
					runtime.Gosched()
				}
			}
		})
	}
	wg.Wait()
	if err := e.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	for id := range ran {
		if n := ran[id].Load(); n != 1 {
			t.Fatalf("task %d ran %d times, want once", id, n)
		}
	}
}

// 超时的 worker 在等锁时不接收 wake，若停下的 worker 与 wake 中待取的 key 合计达到 cap(wake) 后还允许新的 worker 停下，
// Submit 就可能持锁阻塞在已满的 wake 上。
func TestWorkerDoesNotParkWhenWakeCouldFill(t *testing.T) {
	e := New(64, 10)
	defer e.Close()
	e.mu.Lock()
	defer e.mu.Unlock()
	// 模拟 cap(wake) 个已超时、正在等锁的 worker：Submit 已把 key 交给它们，但还没被取走。
	for range cap(e.wake) {
		e.wake <- "k"
	}
	if e.mayParkLocked() {
		t.Fatal("a worker may park while wake is full of keys no worker has taken")
	}
	<-e.wake
	if !e.mayParkLocked() {
		t.Fatal("a worker may not park while wake has room")
	}
	e.parked = cap(e.wake) - len(e.wake)
	if e.mayParkLocked() {
		t.Fatal("a worker may park while parked workers and pending keys already fill wake")
	}
}

// 用 math.MaxInt 表示不设上限时，总排队上限不能溢出成负数。
func TestHugeLimitsDoNotOverflow(t *testing.T) {
	e := New(math.MaxInt, 32)
	defer e.Close()
	if e.maxQueued != math.MaxInt {
		t.Fatalf("maxQueued = %d, want math.MaxInt", e.maxQueued)
	}
	ran := make(chan struct{})
	if err := e.Submit("k", func() { close(ran) }); err != nil {
		t.Fatalf("Submit = %v, want nil", err)
	}
	<-ran
	if err := e.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
}
