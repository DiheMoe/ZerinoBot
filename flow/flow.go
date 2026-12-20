package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
)

const (
	defaultIdleTimeout = 5 * time.Minute
	defaultMaxRetries  = 3
)

// Action 决定步骤执行后对话如何继续。
type Action int

const (
	// Next 进入下一步，已在最后一步时结束对话。
	Next Action = iota + 1

	// Retry 停留在当前步等待下次回答。
	Retry

	// End 结束对话。
	End
)

// ExitReason 是对话未完成而结束的原因。
type ExitReason int

const (
	// ExitCanceled 表示用户发送了 [WithCancelOn] 指定的取消词。
	ExitCanceled ExitReason = iota + 1

	// ExitIdleTimeout 表示用户回复超过 [WithIdleTimeout]。
	// 仅在超时后 10 分钟内收到该会话新消息时惰性触发 [Flow.OnExit]，随后消息继续匹配其他路由（OnExit 报错时中止），因此勿依赖它释放资源。
	ExitIdleTimeout

	// ExitTooManyRetries 表示同一步返回 Retry 超过 [WithMaxRetriesPerStep]。
	ExitTooManyRetries
)

// String 返回 r 的英文名称。
func (r ExitReason) String() string {
	switch r {
	case ExitCanceled:
		return "canceled"
	case ExitIdleTimeout:
		return "idle_timeout"
	case ExitTooManyRetries:
		return "too_many_retries"
	}
	return "ExitReason(" + strconv.Itoa(int(r)) + ")"
}

// Option 是 [New] 的可选配置。
type Option func(*options)

type options struct {
	idleTimeout time.Duration
	maxRetries  int
	cancel      []string
}

// WithIdleTimeout 设置每步等待用户回复的超时时间（默认 5 分钟），d 小于等于 0 时 panic。
func WithIdleTimeout(d time.Duration) Option {
	if d <= 0 {
		panic("flow: idle timeout must be positive")
	}
	return func(o *options) { o.idleTimeout = d }
}

// WithMaxRetriesPerStep 设置单步允许返回 Retry 的上限（默认 3 次），n 小于 0 时 panic。
func WithMaxRetriesPerStep(n int) Option {
	if n < 0 {
		panic("flow: max retries must not be negative")
	}
	return func(o *options) { o.maxRetries = n }
}

// Retries 返回当前这一步已经返回 [Retry] 的次数，只在 [Flow.Step] 注册的步骤函数里有效，其他地方返回 0。
// 它等于 [WithMaxRetriesPerStep] 的上限时，这一步再返回 Retry 就会以 [ExitTooManyRetries] 结束对话。
// 正在运行的这一次不算在内：例如上限是 3 时，这一步第一次运行时返回 0，前三次都返回 Retry 以后，第四次运行时返回 3，这一次再返回 Retry 就结束对话。
// 步骤可以在这时直接返回 [End] 并自己回复，以免步骤的回复和 [Flow.OnExit] 的回复都发给同一条消息。
func Retries(ctx context.Context) int {
	n, _ := ctx.Value(retriesKey{}).(int)
	return n
}

type retriesKey struct{}

// WithCancelOn 设置精确匹配 [zerino.Ctx.Text] 的取消词（自动裁剪首尾空白，后设覆盖前设），裁剪后为空时 panic。
func WithCancelOn(words ...string) Option {
	trimmed := make([]string, len(words))
	for i, w := range words {
		trimmed[i] = strings.TrimSpace(w)
		if trimmed[i] == "" {
			panic("flow: empty cancel word")
		}
	}
	return func(o *options) { o.cancel = trimmed }
}

// Flow 定义一个多轮对话，T 为步骤间 JSON 持久化到 Store 的状态数据（仅导出字段生效）。
// 构建阶段须在单 goroutine 中完成，交给 [StartHandler] 后冻结为并发只读，再调用 Step 或 OnExit 会 panic。
type Flow[T any] struct {
	name   string
	opts   options
	steps  []func(c *zerino.Ctx, s *T) (Action, error)
	onExit func(c *zerino.Ctx, s *T, r ExitReason) error
	frozen atomic.Bool
}

// New 创建名为 name 的 Flow，name 为空时 panic。
// 变更 T 的结构或增删调换步骤后应更换 name（如加版本后缀），避免与 Store 中旧状态冲突。
func New[T any](name string, opts ...Option) *Flow[T] {
	if name == "" {
		panic("flow: empty flow name")
	}
	o := options{idleTimeout: defaultIdleTimeout, maxRetries: defaultMaxRetries}
	for _, opt := range opts {
		opt(&o)
	}
	return &Flow[T]{name: name, opts: o}
}

// Step 在末尾追加一个步骤，步骤返回错误（含 [zerino.SkipRoute]）或 panic 时直接结束对话并交给 [zerino.WithOnError]。
// step 为 nil 时 panic。
func (f *Flow[T]) Step(step func(c *zerino.Ctx, s *T) (Action, error)) *Flow[T] {
	f.mutable()
	if step == nil {
		panic("flow: nil step")
	}
	f.steps = append(f.steps, step)
	return f
}

// OnExit 设置对话因取消、超时或重试超限结束时的回调，返回的错误（含 [zerino.SkipRoute]）交给 [zerino.WithOnError]。
// 回调内对 s 的修改不会持久化。
func (f *Flow[T]) OnExit(fn func(c *zerino.Ctx, s *T, r ExitReason) error) *Flow[T] {
	f.mutable()
	f.onExit = fn
	return f
}

func (f *Flow[T]) mutable() {
	if f.frozen.Load() {
		panic("flow: flow " + strconv.Quote(f.name) + " modified after StartHandler")
	}
}

type compiled struct {
	options
	name     string
	steps    int
	initial  []byte
	execStep func(c *zerino.Ctx, step int, data []byte) (Action, []byte, error)
	onExit   func(c *zerino.Ctx, data []byte, r ExitReason) error
}

func (f *Flow[T]) compile() *compiled {
	f.frozen.Store(true)
	if len(f.steps) == 0 {
		panic("flow: flow " + strconv.Quote(f.name) + " has no steps")
	}
	initial, err := json.Marshal(new(T))
	if err != nil {
		panic(fmt.Sprintf("flow: flow %q cannot encode its data: %v", f.name, err))
	}
	name, steps := f.name, f.steps
	var onExit func(c *zerino.Ctx, data []byte, r ExitReason) error
	if fn := f.onExit; fn != nil {
		onExit = func(c *zerino.Ctx, data []byte, r ExitReason) error {
			var s T
			if err := json.Unmarshal(data, &s); err != nil {
				return fmt.Errorf("flow: decode data of %s: %w", name, err)
			}
			err := fn(c, &s, r)
			if errors.Is(err, zerino.SkipRoute) {
				return fmt.Errorf("flow: OnExit of %s returned zerino.SkipRoute, which OnExit cannot return", name)
			}
			return err
		}
	}
	return &compiled{
		options: f.opts,
		name:    name,
		steps:   len(steps),
		initial: initial,
		onExit:  onExit,
		execStep: func(c *zerino.Ctx, step int, data []byte) (Action, []byte, error) {
			var s T
			if err := json.Unmarshal(data, &s); err != nil {
				return 0, nil, fmt.Errorf("flow: decode data of %s: %w", name, err)
			}
			action, err := steps[step](c, &s)
			if errors.Is(err, zerino.SkipRoute) {
				return 0, nil, fmt.Errorf("flow: %s step %d returned zerino.SkipRoute, which a step cannot return", name, step)
			}
			if err != nil {
				return 0, nil, fmt.Errorf("flow: %s step %d: %w", name, step, err)
			}
			data, err = json.Marshal(&s)
			if err != nil {
				return 0, nil, fmt.Errorf("flow: encode data of %s: %w", name, err)
			}
			return action, data, nil
		},
	}
}

func (f *compiled) exit(c *zerino.Ctx, data []byte, r ExitReason) error {
	if f.onExit == nil {
		return nil
	}
	return f.onExit(c, data, r)
}

func (f *compiled) cancels(text string) bool {
	return slices.Contains(f.cancel, text)
}
