package keyed

import (
	"context"
	"errors"
	"math"
	"sync"
	"time"
)

var (
	// ErrFull 表示排队等待的任务已经达到上限，新任务没有被接收。
	ErrFull = errors.New("keyed: queue full")
	// ErrClosed 表示 Executor 已经关闭，新任务没有被接收。
	ErrClosed = errors.New("keyed: closed")
)

const (
	// 空闲的 worker goroutine 最多保留这么多个，复用它们已经扩好的栈，避免每个任务都新建 goroutine。
	maxParked = 32
	// 空闲超过这么久的 worker 退出。
	parkTimeout = 30 * time.Second
	// 用完的队列最多缓存这么多个，供新 key 复用。
	maxFreeQueues = 64
)

// Executor 按 key 轮流排队并发执行任务，并发安全，用完须调用 [Executor.Close] 让空闲的 worker 退出。
type Executor struct {
	maxConcurrency  int
	maxQueuedPerKey int
	maxQueued       int

	mu         sync.Mutex
	queues     map[string]*queue
	free       []*queue
	ready      fifo
	workers    int // 正在执行任务的 worker
	queued     int
	unfinished int
	idle       chan struct{} // 有 Wait 在等时才创建
	closed     bool

	// parked 是空闲等待中、尚未分到 key 的 worker 数，Submit 向 wake 发送 key 时从中扣除。
	// 超时的 worker 可能正在等锁而没有接收 wake，所以只有 parked+len(wake) 小于 cap(wake) 时才允许新的 worker 停下，
	// 见 [Executor.mayParkLocked]。
	parked int
	wake   chan string
}

type queue struct {
	tasks []func()
}

// New 创建 Executor，参数小于等于 0 时 panic。
func New(maxConcurrency, maxQueuedPerKey int) *Executor {
	if maxConcurrency <= 0 || maxQueuedPerKey <= 0 {
		panic("keyed: maxConcurrency and maxQueuedPerKey must be positive")
	}
	// 两者都很大时（如用 math.MaxInt 表示不设上限）乘积会溢出成负数，导致每次提交都返回 ErrFull。
	maxQueued := math.MaxInt
	if maxQueuedPerKey <= math.MaxInt/maxConcurrency {
		maxQueued = maxConcurrency * maxQueuedPerKey
	}
	return &Executor{
		maxConcurrency:  maxConcurrency,
		maxQueuedPerKey: maxQueuedPerKey,
		maxQueued:       maxQueued,
		queues:          make(map[string]*queue),
		wake:            make(chan string, min(maxConcurrency, maxParked)),
	}
}

// Submit 将 task 排入 key 队列，队满返回 [ErrFull]，已关闭返回 [ErrClosed]，调用方须自行 recover task 内的 panic。
func (e *Executor) Submit(key string, task func()) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return ErrClosed
	}
	q, ok := e.queues[key]
	if (ok && len(q.tasks) >= e.maxQueuedPerKey) || e.queued >= e.maxQueued {
		return ErrFull
	}
	if !ok {
		q = e.newQueue()
		e.queues[key] = q
		e.ready.push(key)
	}
	q.tasks = append(q.tasks, task)
	e.queued++
	e.unfinished++
	if e.workers < e.maxConcurrency && e.ready.len() > 0 {
		e.workers++
		next := e.ready.pop()
		if e.parked > 0 {
			e.parked--
			e.wake <- next
		} else {
			go e.work(next)
		}
	}
	return nil
}

func (e *Executor) newQueue() *queue {
	if n := len(e.free); n > 0 {
		q := e.free[n-1]
		e.free[n-1] = nil
		e.free = e.free[:n-1]
		return q
	}
	return &queue{}
}

func (e *Executor) work(key string) {
	// task 调用 runtime.Goexit 时由 defer 归还并发名额并接续调度。
	inTask := false
	defer func() {
		if !inTask {
			return
		}
		e.mu.Lock()
		if next, ok := e.next(key, e.queues[key]); ok {
			go e.work(next)
		}
		e.mu.Unlock()
	}()
	var timer *time.Timer
	for {
		e.mu.Lock()
		q := e.queues[key]
		task := q.tasks[0]
		// 原地前移而不是重新切片，保留底层数组的容量供队列复用。
		n := copy(q.tasks, q.tasks[1:])
		q.tasks[n] = nil
		q.tasks = q.tasks[:n]
		e.queued--
		e.mu.Unlock()

		inTask = true
		task()
		inTask = false

		e.mu.Lock()
		next, ok := e.next(key, q)
		park := !ok && e.mayParkLocked()
		if park {
			e.parked++
		}
		e.mu.Unlock()
		if !ok {
			if !park {
				return
			}
			if timer == nil {
				timer = time.NewTimer(parkTimeout)
			} else {
				timer.Reset(parkTimeout)
			}
			if next, ok = e.waitForKey(timer); !ok {
				return
			}
		}
		key = next
	}
}

// mayParkLocked 报告刚空闲下来的 worker 能否停下等待新的 key，调用方须持有 e.mu。
// Submit 只在 parked 大于 0 时持锁向 wake 发送，而 len(wake) 在持锁期间只会因 worker 接收而变小，
// 所以保持 parked+len(wake) 不超过 cap(wake)，就能保证这次发送不会因 wake 已满而持锁阻塞。
func (e *Executor) mayParkLocked() bool {
	return !e.closed && e.parked+len(e.wake) < cap(e.wake)
}

// waitForKey 在空闲时等待 Submit 分来的 key，超时或 Executor 关闭时返回 false。
func (e *Executor) waitForKey(timer *time.Timer) (string, bool) {
	select {
	case key, ok := <-e.wake:
		return key, ok
	case <-timer.C:
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	// 超时的同时可能有 Submit 已为空闲 worker 放入了 key，此时接手而不是退出。
	select {
	case key, ok := <-e.wake:
		return key, ok
	default:
		e.parked--
		return "", false
	}
}

func (e *Executor) next(key string, q *queue) (string, bool) {
	if len(q.tasks) > 0 {
		e.ready.push(key)
	} else {
		delete(e.queues, key)
		if len(e.free) < maxFreeQueues {
			e.free = append(e.free, q)
		}
	}
	e.unfinished--
	if e.unfinished == 0 && e.idle != nil {
		close(e.idle)
		e.idle = nil
	}
	if e.ready.len() == 0 {
		e.workers--
		return "", false
	}
	return e.ready.pop(), true
}

// Close 停止接收新任务，已提交任务继续执行，空闲的 worker 随即退出。
func (e *Executor) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return
	}
	e.closed = true
	close(e.wake)
}

// Wait 等待所有已提交任务完成，ctx 先结束时返回 ctx.Err()。
func (e *Executor) Wait(ctx context.Context) error {
	e.mu.Lock()
	if e.unfinished == 0 {
		e.mu.Unlock()
		return nil
	}
	if e.idle == nil {
		e.idle = make(chan struct{})
	}
	idle := e.idle
	e.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type fifo struct {
	items []string
	head  int
}

func (f *fifo) len() int { return len(f.items) - f.head }

func (f *fifo) push(s string) {
	if f.head > 0 && len(f.items) == cap(f.items) {
		n := copy(f.items, f.items[f.head:])
		clear(f.items[n:])
		f.items = f.items[:n]
		f.head = 0
	}
	f.items = append(f.items, s)
}

func (f *fifo) pop() string {
	s := f.items[f.head]
	f.items[f.head] = ""
	f.head++
	if f.head == len(f.items) {
		f.items = f.items[:0]
		f.head = 0
	}
	return s
}
