package keyed

import (
	"context"
	"errors"
	"sync"
)

var (
	// ErrFull 表示排队等待的任务已经达到上限，新任务没有被接收。
	ErrFull = errors.New("keyed: queue full")
	// ErrClosed 表示 Executor 已经关闭，新任务没有被接收。
	ErrClosed = errors.New("keyed: closed")
)

// Executor 按 key 轮流排队并发执行任务，并发安全。
type Executor struct {
	maxConcurrency  int
	maxQueuedPerKey int
	maxQueued       int

	mu         sync.Mutex
	queues     map[string]*queue
	ready      fifo
	workers    int
	queued     int
	unfinished int
	idle       chan struct{}
	closed     bool
}

type queue struct {
	tasks []func()
}

// New 创建 Executor，参数小于等于 0 时 panic。
func New(maxConcurrency, maxQueuedPerKey int) *Executor {
	if maxConcurrency <= 0 || maxQueuedPerKey <= 0 {
		panic("keyed: maxConcurrency and maxQueuedPerKey must be positive")
	}
	return &Executor{
		maxConcurrency:  maxConcurrency,
		maxQueuedPerKey: maxQueuedPerKey,
		maxQueued:       maxConcurrency * maxQueuedPerKey,
		queues:          make(map[string]*queue),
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
		q = &queue{}
		e.queues[key] = q
		e.ready.push(key)
	}
	q.tasks = append(q.tasks, task)
	e.queued++
	if e.unfinished == 0 {
		e.idle = make(chan struct{})
	}
	e.unfinished++
	if e.workers < e.maxConcurrency && e.ready.len() > 0 {
		e.workers++
		go e.work(e.ready.pop())
	}
	return nil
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
	for {
		e.mu.Lock()
		q := e.queues[key]
		task := q.tasks[0]
		q.tasks[0] = nil
		q.tasks = q.tasks[1:]
		e.queued--
		e.mu.Unlock()

		inTask = true
		task()
		inTask = false

		e.mu.Lock()
		next, ok := e.next(key, q)
		e.mu.Unlock()
		if !ok {
			return
		}
		key = next
	}
}

func (e *Executor) next(key string, q *queue) (string, bool) {
	if len(q.tasks) > 0 {
		e.ready.push(key)
	} else {
		delete(e.queues, key)
	}
	e.unfinished--
	if e.unfinished == 0 {
		close(e.idle)
	}
	if e.ready.len() == 0 {
		e.workers--
		return "", false
	}
	return e.ready.pop(), true
}

// Close 停止接收新任务，已提交任务继续执行。
func (e *Executor) Close() {
	e.mu.Lock()
	e.closed = true
	e.mu.Unlock()
}

// Wait 等待所有已提交任务完成，ctx 先结束时返回 ctx.Err()。
func (e *Executor) Wait(ctx context.Context) error {
	e.mu.Lock()
	if e.unfinished == 0 {
		e.mu.Unlock()
		return nil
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
