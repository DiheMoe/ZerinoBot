package zerino

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"sync"

	"github.com/DiheMoe/ZerinoBot/internal/lifecycle"
)

const startConcurrency = 16

// Manager 在一个进程里运行多个机器人，必须用 [NewManager] 创建，零值不能使用，可被多个 goroutine 同时使用。
// 注册到 Manager 的 Bot 由 Manager 统一启动和关停。
// Start、Shutdown、Register 和 Unregister 串行执行，排队等待期间 ctx 结束或在生命周期钩子中重入调用时返回 [ErrLifecycleBusy]。
type Manager struct {
	life *lifecycle.Machine

	mu   sync.RWMutex
	bots map[string]*Bot
}

// NewManager 创建一个空的 Manager。
func NewManager() *Manager {
	return &Manager{
		life: lifecycle.NewMachine(),
		bots: make(map[string]*Bot),
	}
}

// Register 把未启动的 b 加入 Manager，若 Manager 已在运行则同步启动 b。
// b 或 Manager 已关停返回包装了 [ErrStopped] 的错误，同 AppID 已存在返回 [ErrDuplicateApp]，排队等待期间 ctx 结束返回 [ErrLifecycleBusy]，b 为 nil 时 panic。
func (m *Manager) Register(ctx context.Context, b *Bot) error {
	if b == nil {
		panic("zerino: nil bot")
	}
	turn, err := begin(ctx, "manager", m.life.Begin)
	if err != nil {
		return err
	}
	defer turn.End()

	if turn.State() == lifecycle.Stopped {
		return fmt.Errorf("%w: manager already shut down", ErrStopped)
	}
	if _, ok := m.Bot(b.appID); ok {
		return fmt.Errorf("%w: %s", ErrDuplicateApp, b.appID)
	}
	if b.stopped() {
		return fmt.Errorf("%w: bot %s already shut down or failed to start", ErrStopped, b.appID)
	}
	if !b.startable() {
		return fmt.Errorf("zerino: register bot %s: bot has already been started", b.appID)
	}
	if turn.State() == lifecycle.Running {
		if err := turn.Call(ctx, b.Start); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.bots[b.appID] = b
	m.mu.Unlock()
	return nil
}

// Unregister 关停并移除对应 appID 的 Bot，关停规则见 [Bot.Shutdown]。
// 找不到返回 [ErrUnknownApp]，排队等待期间 ctx 结束返回 [ErrLifecycleBusy]。
func (m *Manager) Unregister(ctx context.Context, appID string) error {
	// 先做自关停检查防止与在途操作死锁，进入临界区后 b.Shutdown 会再校验一次。
	if b, ok := m.Bot(appID); ok {
		if err := b.selfShutdownError(ctx); err != nil {
			return err
		}
	}
	turn, err := begin(ctx, "manager", m.life.Begin)
	if err != nil {
		return err
	}
	defer turn.End()

	b, ok := m.Bot(appID)
	if !ok {
		return ErrUnknownApp
	}
	err = turn.Call(ctx, b.Shutdown)
	// 按 Bot 实际阶段决定是否移除，避免因停止钩子返回其他错误而遗留已停的 Bot。
	if !b.stopped() {
		return err
	}
	m.mu.Lock()
	delete(m.bots, appID)
	m.mu.Unlock()
	return err
}

// Bot 返回对应 appID 的 Bot，可供 webhook.NewMultiHandler(m.Bot) 使用。
func (m *Manager) Bot(appID string) (*Bot, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.bots[appID]
	return b, ok
}

// Bots 按不确定顺序遍历调用时刻已注册的 Bot 快照。
func (m *Manager) Bots() iter.Seq[*Bot] {
	return func(yield func(*Bot) bool) {
		for _, b := range m.all() {
			if !yield(b) {
				return
			}
		}
	}
}

// Start 并发启动所有已注册的 Bot（最多同时 16 个），启动失败并进入关停态的 Bot 会被移除，其余照常运行并合并返回失败错误。
// 已在运行返回包装了 [ErrAlreadyRunning] 的错误，已关停返回包装了 [ErrStopped] 的错误，排队等待期间 ctx 结束返回 [ErrLifecycleBusy]。
func (m *Manager) Start(ctx context.Context) error {
	failed, err := m.start(ctx)
	if err != nil {
		return err
	}
	errs := make([]error, len(failed))
	for i, f := range failed {
		errs[i] = fmt.Errorf("zerino: bot %s: %w", f.bot.appID, f.err)
	}
	return errors.Join(errs...)
}

type startFailure struct {
	bot *Bot
	err error
}

func (m *Manager) start(ctx context.Context) (failed []startFailure, err error) {
	turn, err := begin(ctx, "manager", m.life.Begin)
	if err != nil {
		return nil, err
	}
	defer turn.End()

	switch turn.State() {
	case lifecycle.Running:
		return nil, fmt.Errorf("%w: manager already started", ErrAlreadyRunning)
	case lifecycle.Stopped:
		return nil, fmt.Errorf("%w: manager already shut down", ErrStopped)
	}
	bots := m.all()
	errs := make([]error, len(bots))
	sem := make(chan struct{}, startConcurrency)
	var wg sync.WaitGroup
	for i, b := range bots {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			errs[i] = turn.Call(ctx, b.Start)
		})
	}
	wg.Wait()

	m.mu.Lock()
	for i, err := range errs {
		if err == nil {
			continue
		}
		failed = append(failed, startFailure{bots[i], err})
		if bots[i].stopped() {
			delete(m.bots, bots[i].appID)
		}
	}
	m.mu.Unlock()
	turn.Set(lifecycle.Running)
	return failed, nil
}

// Shutdown 并发关停所有 Bot，全部关停后 Manager 才进入已关停阶段，之后再调用直接返回 nil。
// 有 Bot 等待关停超时时返回包装了 [ErrLifecycleBusy] 的错误，可再次调用 Shutdown 继续关停剩余 Bot。
// 若 ctx 来自任一 Bot 的 handler、HTTP handler 或后台任务，直接返回错误。
func (m *Manager) Shutdown(ctx context.Context) error {
	if m.life.State() != lifecycle.Stopped {
		if err := m.selfShutdownError(ctx); err != nil {
			return err
		}
	}
	turn, err := begin(ctx, "manager", m.life.Begin)
	if err != nil {
		return err
	}
	defer turn.End()

	if turn.State() == lifecycle.Stopped {
		return nil
	}
	if err := m.selfShutdownError(ctx); err != nil {
		return err
	}
	bots := m.all()
	errs := make([]error, len(bots))
	var wg sync.WaitGroup
	for i, b := range bots {
		wg.Go(func() {
			if err := turn.Call(ctx, b.Shutdown); err != nil {
				errs[i] = fmt.Errorf("zerino: bot %s: %w", b.appID, err)
			}
		})
	}
	wg.Wait()
	// 任一 Bot 未停时保持当前阶段，留待下次 Shutdown 重试，因此也不能提前进入 Stopping。
	for _, b := range bots {
		if !b.stopped() {
			return errors.Join(errs...)
		}
	}
	turn.Set(lifecycle.Stopped)
	return errors.Join(errs...)
}

func (m *Manager) selfShutdownError(ctx context.Context) error {
	for _, b := range m.all() {
		if err := b.selfShutdownError(ctx); err != nil {
			return fmt.Errorf("zerino: bot %s: %w", b.appID, err)
		}
	}
	return nil
}

func (m *Manager) all() []*Bot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	bots := make([]*Bot, 0, len(m.bots))
	for _, b := range m.bots {
		bots = append(bots, b)
	}
	return bots
}
