package lifecycle

import (
	"context"
	"errors"
	"sync/atomic"
)

// State 是组件所处的阶段，只会从前面的阶段变到后面的阶段。
type State int32

// 组件的阶段，按先后顺序排列。
const (
	New      State = iota // 还没有启动
	Starting              // 启动的操作正在执行
	Running               // 正在运行
	Stopping              // 关停的操作正在执行
	Stopped               // 已经关停，或者启动失败了，不能再启动
)

// Machine 串行化组件的生命周期操作并维护当前阶段，须用 [NewMachine] 创建，并发安全。
type Machine struct {
	turn     chan struct{}
	state    atomic.Int32
	stopping chan struct{}

	begun   atomic.Uint64
	current atomic.Uint64
}

var (
	// ErrStopping 表示阶段已进入 Stopping 或 Stopped，由 [Machine.BeginBeforeStopping] 返回。
	ErrStopping = errors.New("lifecycle: stopping or stopped")

	// ErrCalledByOperation 表示在当前操作的 [Turn.Call] 回调中重入调用。
	ErrCalledByOperation = errors.New("lifecycle: called by an operation of the same machine")
)

// NewMachine 创建一个处于 New 阶段的 Machine。
func NewMachine() *Machine {
	return &Machine{turn: make(chan struct{}, 1), stopping: make(chan struct{})}
}

// State 返回当前阶段。
func (m *Machine) State() State { return State(m.state.Load()) }

// Begin 等待获取生命周期操作权，返回的 Turn 用完须调用 End。
// Machine 空闲时即使 ctx 已取消也立即获取成功，重入调用返回 [ErrCalledByOperation]。
func (m *Machine) Begin(ctx context.Context) (Turn, error) {
	return m.begin(ctx, nil)
}

// BeginBeforeStopping 与 [Machine.Begin] 相同，但阶段已达或在等待期间进入 Stopping 时返回 [ErrStopping]。
func (m *Machine) BeginBeforeStopping(ctx context.Context) (Turn, error) {
	return m.begin(ctx, m.stopping)
}

func (m *Machine) begin(ctx context.Context, stopping <-chan struct{}) (Turn, error) {
	if running, ok := ctx.Value(callKey{m}).(*atomic.Bool); ok && running.Load() {
		return Turn{}, ErrCalledByOperation
	}
	// 先非阻塞尝试获取，避免空闲时因 ctx 已取消而在 select 中被随机拒绝。
	select {
	case m.turn <- struct{}{}:
		return m.newTurn(stopping)
	default:
	}
	select {
	case m.turn <- struct{}{}:
		return m.newTurn(stopping)
	case <-stopping:
		return Turn{}, ErrStopping
	case <-ctx.Done():
		return Turn{}, ctx.Err()
	}
}

func (m *Machine) newTurn(stopping <-chan struct{}) (Turn, error) {
	if stopping != nil && m.State() >= Stopping {
		<-m.turn
		return Turn{}, ErrStopping
	}
	n := m.begun.Add(1)
	m.current.Store(n)
	return Turn{m: m, n: n}, nil
}

func (m *Machine) set(s State) {
	old := m.State()
	m.state.Store(int32(s))
	if old < Stopping && s >= Stopping {
		close(m.stopping)
	}
}

// Turn 代表当前持有的生命周期操作权，调用 [Turn.End] 后失效，使用零值或已失效的 Turn 会 panic。
type Turn struct {
	m *Machine
	n uint64
}

// State 返回当前阶段。
func (t Turn) State() State {
	t.check()
	return t.m.State()
}

// Set 推进阶段至 s，回退时 panic。
func (t Turn) Set(s State) {
	t.check()
	if s < t.m.State() {
		panic("lifecycle: state cannot go back")
	}
	t.m.set(s)
}

// End 释放操作权，若阶段停留在 Starting 或 Stopping（如中途 panic）则自动置为 Stopped。
func (t Turn) End() {
	t.check()
	if s := t.m.State(); s == Starting || s == Stopping {
		t.m.set(Stopped)
	}
	t.m.current.Store(0)
	<-t.m.turn
}

type callKey struct{ m *Machine }

// Call 运行回调 f 并向其 ctx 注入重入标记，f 返回前用该 ctx 调用同一 Machine 的 Begin 会立即返回 [ErrCalledByOperation]。
func (t Turn) Call(ctx context.Context, f func(ctx context.Context) error) error {
	t.check()
	var running atomic.Bool
	running.Store(true)
	defer running.Store(false)
	return f(context.WithValue(ctx, callKey{t.m}, &running))
}

func (t Turn) check() {
	if t.m == nil {
		panic("lifecycle: zero Turn")
	}
	if t.m.current.Load() != t.n {
		panic("lifecycle: Turn used after End")
	}
}
