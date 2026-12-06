package lifecycle

import (
	"context"
	"sync"
	"sync/atomic"
)

// Gate 统计在途调用并在关闭后等待全部返回，须用 [NewGate] 创建，并发安全。
type Gate struct {
	calls atomic.Int64
	idle  chan struct{}
	once  sync.Once
}

// 将关闭位与计数合并在同一原子字中，使计数归零与关闭判定原子可见。
const closed = 1 << 62

// NewGate 创建一个打开的 Gate。
func NewGate() *Gate {
	return &Gate{idle: make(chan struct{})}
}

// Enter 登记一个调用，Gate 已关闭时返回 false。
func (g *Gate) Enter() bool {
	if g.calls.Add(1)&closed == 0 {
		return true
	}
	g.Leave()
	return false
}

// Leave 在 Enter 返回 true 的调用结束时调用。
func (g *Gate) Leave() {
	if g.calls.Add(-1) == closed {
		g.once.Do(func() { close(g.idle) })
	}
}

// Wait 关闭 Gate 并等待所有在途调用返回，ctx 先结束时返回 ctx.Err()。
func (g *Gate) Wait(ctx context.Context) error {
	if g.calls.Or(closed) == 0 {
		g.once.Do(func() { close(g.idle) })
	}
	select {
	case <-g.idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
