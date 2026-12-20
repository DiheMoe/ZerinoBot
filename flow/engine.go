package flow

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/store"
)

const (
	pluginName = "flow"

	stateArea = "flow"

	defaultBusyTimeout = 3 * time.Second

	expiredGrace = 10 * time.Minute

	fallbackLease = time.Minute

	firstPoll = 50 * time.Millisecond
	maxPoll   = 400 * time.Millisecond
)

// ErrBusy 表示会话被占用：另一实例正在执行该会话的步骤且等待超过 [WithBusyTimeout]，
// 或启动对话时该会话已有对话（如另一实例同时启动了对话，或滚动发布中其他版本的对话正在进行）。
var ErrBusy = errors.New("flow: conversation busy")

// Engine 运行多轮对话并将状态持久化到 Bot 的 Store，通过 [Engine.Plugin] 安装到 Bot，可被多个 goroutine 同时使用。
type Engine struct {
	busyTimeout time.Duration
	plugin      *zerino.Plugin

	mu    sync.RWMutex
	flows map[string]registration
	bots  map[*zerino.Bot]store.Store
}

type registration struct {
	flow any // 交给 StartHandler 的 *Flow[T]
	f    *compiled
}

// EngineOption 是 [NewEngine] 的可选配置。
type EngineOption func(*Engine)

// WithBusyTimeout 设置等待其他实例释放同一会话租约的时限（默认 3 秒），d 小于等于 0 时 panic。
func WithBusyTimeout(d time.Duration) EngineOption {
	if d <= 0 {
		panic("flow: busy timeout must be positive")
	}
	return func(e *Engine) { e.busyTimeout = d }
}

// NewEngine 创建一个 Engine。
func NewEngine(opts ...EngineOption) *Engine {
	e := &Engine{busyTimeout: defaultBusyTimeout, flows: make(map[string]registration), bots: make(map[*zerino.Bot]store.Store)}
	for _, opt := range opts {
		opt(e)
	}
	e.plugin = e.newPlugin()
	return e
}

func (e *Engine) newPlugin() *zerino.Plugin {
	p := zerino.NewPlugin(pluginName)
	p.OnStart(func(_ context.Context, b *zerino.Bot) error {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.bots[b] = b.StoreFor(stateArea)
		return nil
	})
	p.OnStop(func(_ context.Context, b *zerino.Bot) error {
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.bots, b)
		return nil
	})
	zerino.On[event.Event](p).Priority(math.MinInt).Rules(e.hasConversation).
		Handle(func(c *zerino.Ctx, _ event.Event) error { return e.resume(c) })
	return p
}

// StartHandler 在 e 上注册 f 并返回启动它的 handler，需绑定在已安装 [Engine.Plugin] 的 Bot 上。
// 路由无截止时间（如 [zerino.Matcher.NoTimeout]）时第 0 步的租约与 Ctx 仍受 1 分钟上限约束。
// 会话已有对话时不覆盖它，返回包装了 [ErrBusy] 的错误。
// 重名注册不同 Flow、无步骤或 T 零值不可 JSON 编码时 panic。
func StartHandler[T any](e *Engine, f *Flow[T]) zerino.Handler {
	cf := f.compile()
	e.mu.Lock()
	defer e.mu.Unlock()
	if r, ok := e.flows[cf.name]; ok {
		if r.flow != any(f) {
			panic("flow: duplicate flow name " + strconv.Quote(cf.name))
		}
		cf = r.f
	} else {
		e.flows[cf.name] = registration{flow: f, f: cf}
	}
	return func(c *zerino.Ctx) error { return e.start(c, cf) }
}

// Plugin 返回名为 flow 的 Engine 插件（每个 Bot 限装一个，同一插件可装到多个 Bot）。
// 插件以 math.MinInt 优先级截获进行中会话的消息以及按钮、快捷菜单交互，受 [zerino.Bot.Rules] 和 [zerino.Bot.UseRoute] 约束。
// 写入租约出错时会尝试回滚，若回滚也失败，后续消息会等待租约过期或返回 [ErrBusy]。
func (e *Engine) Plugin() *zerino.Plugin { return e.plugin }

type status int

const (
	noConversation status = iota
	invalidState
	stepRunning
	idleTimedOut
	awaitingAnswer
)

func (e *Engine) classify(raw []byte, now time.Time) (state, *compiled, status) {
	var st state
	if err := json.Unmarshal(raw, &st); err != nil {
		return state{}, nil, invalidState
	}
	e.mu.RLock()
	f := e.flows[st.Name].f
	e.mu.RUnlock()
	switch {
	case f == nil:
		// 未知 Flow 可能属于滚动发布中的其他版本，跳过并不改动其状态。
		return st, nil, noConversation
	case now.Before(st.LeaseUntil):
		return st, f, stepRunning
	case !f.valid(st):
		return st, f, invalidState
	case !now.Before(st.IdleUntil):
		return st, f, idleTimedOut
	}
	return st, f, awaitingAnswer
}

func answerable(ev event.Event) bool {
	if _, ok := event.MessageOf(ev); ok {
		return true
	}
	it, ok := ev.(*event.Interaction)
	return ok && it.NeedsResponse()
}

// Store 读失败时返回 true，让 resume 把错误传给 zerino.WithOnError。
func (e *Engine) hasConversation(c *zerino.Ctx) bool {
	if !answerable(c.Event()) {
		return false
	}
	raw, err := e.states(c.Bot()).Get(c, c.SessionKey())
	if errors.Is(err, store.ErrNotFound) {
		return false
	}
	if err != nil {
		return true
	}
	_, _, s := e.classify(raw, time.Now())
	return s != noConversation
}

type state struct {
	Name       string          `json:"name"`
	Step       int             `json:"step"`
	Retries    int             `json:"retries"`
	IdleUntil  time.Time       `json:"deadline"`
	LeaseUntil time.Time       `json:"lease_until,omitzero"`
	LeaseOwner string          `json:"lease_owner,omitempty"`
	Data       json.RawMessage `json:"data"`
}

func (s *state) ttl(now time.Time) time.Duration {
	end := s.IdleUntil
	if s.LeaseUntil.After(end) {
		end = s.LeaseUntil
	}
	return end.Sub(now) + expiredGrace
}

func (e *Engine) states(b *zerino.Bot) store.Store {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.bots[b]
}

func leaseUntil(c *zerino.Ctx, now time.Time) time.Time {
	if d, ok := c.Deadline(); ok {
		return d
	}
	return now.Add(fallbackLease)
}

func (f *compiled) valid(st state) bool {
	return st.Step >= 0 && st.Step < f.steps
}

func (e *Engine) start(c *zerino.Ctx, f *compiled) error {
	states := e.states(c.Bot())
	if states == nil {
		return fmt.Errorf("flow: start %s: the engine plugin is not installed on the bot, install Engine.Plugin with Bot.Install", f.name)
	}
	now := time.Now()
	st := state{
		Name:       f.name,
		IdleUntil:  now.Add(f.idleTimeout),
		LeaseUntil: leaseUntil(c, now),
		LeaseOwner: rand.Text(),
		Data:       f.initial,
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("flow: encode state: %w", err)
	}
	// 只在会话没有状态时写入：另一实例可能刚启动了对话，或滚动发布中其他版本的对话正在进行（classify 会跳过它）。
	ok, err := states.CompareAndSwap(c, c.SessionKey(), nil, raw, st.ttl(now))
	if err != nil {
		return errors.Join(fmt.Errorf("flow: start %s: %w", f.name, err), undo(c, states, raw, nil, 0))
	}
	if !ok {
		return fmt.Errorf("flow: start %s: the session already has a conversation: %w", f.name, ErrBusy)
	}
	return e.runStep(c, f, states, st, raw)
}

func (e *Engine) resume(c *zerino.Ctx) error {
	states := e.states(c.Bot())
	waitUntil := time.Now().Add(e.busyTimeout)
	poll := firstPoll
	for {
		raw, err := states.Get(c, c.SessionKey())
		if errors.Is(err, store.ErrNotFound) {
			return zerino.SkipRoute
		}
		if err != nil {
			return fmt.Errorf("flow: load state: %w", err)
		}
		now := time.Now()
		st, f, s := e.classify(raw, now)
		switch s {
		case noConversation:
			return zerino.SkipRoute
		case stepRunning:
			if !now.Before(waitUntil) {
				return fmt.Errorf("flow: wait for %s: %w", st.Name, ErrBusy)
			}
			select {
			case <-c.Done():
				return fmt.Errorf("flow: wait for lease: %w", context.Cause(c))
			case <-time.After(min(poll, waitUntil.Sub(now))):
			}
			poll = min(2*poll, maxPoll)
			continue
		}

		// CAS 删除成功后再调用 OnExit，保证多实例并发下至多触发一次。
		var (
			newRaw []byte
			ttl    time.Duration
			then   func() error
		)
		switch {
		case s == invalidState:
			then = func() error { return zerino.SkipRoute }
		case s == idleTimedOut:
			then = func() error {
				if err := f.exit(c, st.Data, ExitIdleTimeout); err != nil {
					return err
				}
				return zerino.SkipRoute
			}
		case f.cancels(c.Text()):
			then = func() error { return f.exit(c, st.Data, ExitCanceled) }
		default:
			st.LeaseUntil, st.LeaseOwner = leaseUntil(c, now), rand.Text()
			if newRaw, err = json.Marshal(st); err != nil {
				return fmt.Errorf("flow: encode state: %w", err)
			}
			ttl = st.ttl(now)
			then = func() error { return e.runStep(c, f, states, st, newRaw) }
		}
		ok, err := states.CompareAndSwap(c, c.SessionKey(), raw, newRaw, ttl)
		if err != nil {
			// 删除失败时不回滚也不触发 OnExit，避免重复触发已被其他实例删除的对话。
			err = fmt.Errorf("flow: update state: %w", err)
			if newRaw != nil {
				err = errors.Join(err, undo(c, states, newRaw, raw, ttl))
			}
			return err
		}
		if ok {
			return then()
		}
	}
}

func (e *Engine) runStep(c *zerino.Ctx, f *compiled, states store.Store, st state, raw []byte) error {
	returned := false
	defer func() {
		if returned {
			return
		}
		if _, err := save(c, states, raw, nil, 0); err != nil {
			c.Logger().WarnContext(c, "delete flow state", "flow", f.name, "err", err)
		}
	}()
	// 租约到期即取消步骤 Ctx，避免另一实例接手后双执行。
	stepCtx, cancel := context.WithDeadline(c, st.LeaseUntil)
	defer cancel()
	stepCtx = context.WithValue(stepCtx, retriesKey{}, st.Retries)
	action, data, err := f.execStep(c.WithContext(stepCtx), st.Step, st.Data)
	returned = true

	now := time.Now()
	updated := state{Name: st.Name, Step: st.Step, Retries: st.Retries, IdleUntil: now.Add(f.idleTimeout), Data: data}
	end, reason := false, ExitReason(0)
	switch {
	case err != nil:
		end = true
	case action == End, action == Next && st.Step == f.steps-1:
		end = true
	case action == Next:
		updated.Step++
		updated.Retries = 0
	case action == Retry && st.Retries >= f.maxRetries:
		end, reason = true, ExitTooManyRetries
	case action == Retry:
		updated.Retries++
	default:
		end = true
		err = fmt.Errorf("flow: %s step %d returned invalid action %d", f.name, st.Step, action)
	}
	var newRaw []byte
	if !end {
		if newRaw, err = json.Marshal(updated); err != nil {
			err = fmt.Errorf("flow: encode state: %w", err)
		}
	}

	ok, saveErr := save(c, states, raw, newRaw, updated.ttl(now))
	if saveErr != nil {
		return errors.Join(err, fmt.Errorf("flow: save state: %w", saveErr))
	}
	if !ok {
		c.Logger().WarnContext(c, "flow state changed during step", "flow", f.name)
		return err
	}
	if reason != 0 {
		return f.exit(c, data, reason)
	}
	return err
}

func save(c *zerino.Ctx, states store.Store, raw, newRaw []byte, ttl time.Duration) (bool, error) {
	ctx, cancel := zerino.Detached(c)
	defer cancel()
	return states.CompareAndSwap(ctx, c.SessionKey(), raw, newRaw, ttl)
}

func undo(c *zerino.Ctx, states store.Store, written, prev []byte, ttl time.Duration) error {
	if _, err := save(c, states, written, prev, ttl); err != nil {
		return fmt.Errorf("flow: undo state write: %w", err)
	}
	return nil
}
