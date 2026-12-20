package zerino

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/internal/keyed"
	"github.com/DiheMoe/ZerinoBot/internal/lifecycle"
	"github.com/DiheMoe/ZerinoBot/store"
)

const (
	defaultHandlerTimeout      = 60 * time.Second
	defaultMaxConcurrency      = 512
	defaultMaxQueuedPerSession = 32
)

const detachedTimeout = 5 * time.Second

// 根包自己在 Store 里的区域，[Bot.StoreFor] 不能打开它们。
const (
	appArea       = "app"
	dedupArea     = "dedup"
	onceArea      = "once"
	triggeredArea = "triggered"
	msgseqArea    = "msgseq"
)

const stuckWarnAfter = 5 * time.Second

// Bot 是一个 QQ 机器人，必须用 [New] 创建，零值不能使用，可被多个 goroutine 同时使用。
// Start 或 Shutdown 之后再注册路由、规则、HTTP handler、中间件、钩子或后台任务会 panic，插件在运行中也可安装和卸载，见 [Bot.Install]。
//
// Bot 自带最先启动、最后停止的默认插件，路由注册以及 OnStart、OnStop、Background、HandleHTTP 均挂在默认插件上，Rules、Use 和 UseRoute 作用于整个 Bot。
//
// Start、Shutdown、Install 和 Uninstall 为生命周期操作，串行执行，排队等待期间 ctx 结束返回 [ErrLifecycleBusy]。
// Install 和 Uninstall 遇到正在关停或已关停的 Bot 时直接返回 [ErrStopped]。
// 在钩子中用钩子的 ctx（或其派生 ctx）调用同一 Bot 的生命周期操作时，直接返回 [ErrLifecycleBusy]。
type Bot struct {
	appID string
	cfg   config
	api   *api.Client

	appStore       store.Store
	dedupStore     store.Store
	onceStore      store.Store
	triggeredStore store.Store
	seqStore       store.Store

	life *lifecycle.Machine

	defaultPlugin *Plugin

	// plugins 只由持有 Turn 的生命周期操作读写。
	plugins []*pluginRun

	table atomic.Pointer[routeTable]

	runCtx    context.Context
	cancelRun context.CancelFunc

	mu       sync.Mutex
	rules    []Rule
	mws      []Middleware
	routeMws []Middleware

	// handler 和 exec 在原子写入 Running 之前初始化完毕，之后只读，读方均在读到 Running 后访问，无需加锁。
	handler Handler
	exec    *keyed.Executor

	shutdownCtx atomic.Pointer[context.Context]
	dropped     atomic.Int64
	inFlight    atomic.Int64

	// 去重标记的值，由每个 Bot 一个的随机前缀加自增序号组成，多实例共享 Store 时也不会重复。
	markerPrefix string
	markerSeq    atomic.Uint64
}

type config struct {
	store               store.Store
	triggeredMessages   bool
	logger              *slog.Logger
	httpClient          *http.Client
	baseURL             string
	tokenURL            string
	handlerTimeout      time.Duration
	maxConcurrency      int
	maxQueuedPerSession int
	onError             func(*Ctx, error)
	sessionKeyFunc      func(ev event.Event, def string) string
	commandPrefixes     []string
	nicknames           []string
	superUsers          []string
}

// Option 修改 [New] 创建的 Bot 的配置，有默认值的选项收到 nil 或空字符串时使用默认值。
type Option func(*config)

// WithStore 设置 Bot 使用的 Store，默认是 [store.NewMemory]，多实例部署时所有实例必须共享同一个 Store。
func WithStore(s store.Store) Option {
	return func(c *config) { c.store = s }
}

// WithTriggeredMessages 开启触发消息记录，将处理消息事件时发出的消息（见 [Ctx.SentMessages]）按用户消息 ID 写入 Store 保留 60 分钟，供 [Bot.TriggeredMessages] 查询。
// 写入失败只记 Warn 日志，不影响发送结果。
func WithTriggeredMessages() Option {
	return func(c *config) { c.triggeredMessages = true }
}

// WithLogger 设置记录日志用的 slog.Logger，默认是 slog.Default()。
func WithLogger(l *slog.Logger) Option {
	return func(c *config) { c.logger = l }
}

// WithHTTPClient 设置调用 OpenAPI 用的 http.Client，默认值和重定向策略见 [api.WithHTTPClient]。
func WithHTTPClient(hc *http.Client) Option {
	return func(c *config) { c.httpClient = hc }
}

// WithBaseURL 设置 OpenAPI 的地址，默认是 [api.DefaultBaseURL]，沙箱环境传 [api.SandboxBaseURL]。
func WithBaseURL(u string) Option {
	return func(c *config) { c.baseURL = u }
}

// WithTokenURL 设置获取 access token 的地址，默认是 [api.DefaultTokenURL]。
func WithTokenURL(u string) Option {
	return func(c *config) { c.tokenURL = u }
}

// WithHandlerTimeout 设置每个事件的处理时限，默认 60 秒，个别路由可用 [Matcher.NoTimeout] 豁免，d 小于等于 0 时 panic。
func WithHandlerTimeout(d time.Duration) Option {
	if d <= 0 {
		panic("zerino: handler timeout must be positive")
	}
	return func(c *config) { c.handlerTimeout = d }
}

// WithMaxConcurrency 设置同时处理的事件数上限，默认 512，n 小于等于 0 时 panic。
func WithMaxConcurrency(n int) Option {
	if n <= 0 {
		panic("zerino: concurrency must be positive")
	}
	return func(c *config) { c.maxConcurrency = n }
}

// WithMaxQueuedPerSession 设置每个会话排队的事件数上限，默认 32，全局总排队上限为该值乘以 [WithMaxConcurrency]，n 小于等于 0 时 panic。
func WithMaxQueuedPerSession(n int) Option {
	if n <= 0 {
		panic("zerino: queue limit must be positive")
	}
	return func(c *config) { c.maxQueuedPerSession = n }
}

// WithOnError 设置 handler 返回错误或发生 panic 时的回调，默认记一条 Error 日志。
// f 收到的是传给最外层中间件的原始 Ctx。
func WithOnError(f func(c *Ctx, err error)) Option {
	return func(c *config) { c.onError = f }
}

// WithSessionKeyFunc 自定义事件的会话划分，def 为默认会话（见 [Ctx.SessionKey]），f 返回空字符串时使用 def。
// f 在 ack 前被并发调用，必须快速返回且结果仅取决于 ev 和 def，f 中的 panic 不会被恢复。
func WithSessionKeyFunc(f func(ev event.Event, def string) string) Option {
	return func(c *config) { c.sessionKeyFunc = f }
}

// WithCommandPrefixes 设置命令前缀，默认是 "" 和 "/"，未传入任何前缀时使用默认值。
func WithCommandPrefixes(prefixes ...string) Option {
	if len(prefixes) == 0 {
		return func(*config) {}
	}
	prefixes = slices.Clone(prefixes)
	return func(c *config) { c.commandPrefixes = prefixes }
}

// WithNicknames 设置机器人的昵称，以昵称加分隔符（空白、中英文逗号或冒号，或消息结尾）开头的消息视为对机器人说，见 [Ctx.IsToMe] 和 [Ctx.Text]。
// names 中含空字符串时 panic。
func WithNicknames(names ...string) Option {
	if slices.Contains(names, "") {
		panic("zerino: empty nickname")
	}
	names = slices.Clone(names)
	return func(c *config) { c.nicknames = names }
}

// WithSuperUsers 设置超级用户的 openid，供 [github.com/DiheMoe/ZerinoBot/rule.OnlySuperUsers] 使用。
// openid 在群里是 member_openid，在单聊里是 user_openid，两者不同时均需列出，openids 中含空字符串时 panic。
func WithSuperUsers(openids ...string) Option {
	if slices.Contains(openids, "") {
		panic("zerino: empty openid")
	}
	openids = slices.Clone(openids)
	return func(c *config) { c.superUsers = openids }
}

// New 创建一个 Bot，appID 含有冒号时 panic。
func New(appID, secret string, opts ...Option) *Bot {
	// 禁止冒号以防不同 Bot 的 Store key 前缀（zerino:<AppID>:<area>:）冲突。
	if strings.Contains(appID, ":") {
		panic("zerino: AppID " + strconv.Quote(appID) + " contains a colon")
	}
	cfg := config{
		handlerTimeout:      defaultHandlerTimeout,
		maxConcurrency:      defaultMaxConcurrency,
		maxQueuedPerSession: defaultMaxQueuedPerSession,
		commandPrefixes:     []string{"", "/"},
	}
	for _, o := range opts {
		o(&cfg)
	}
	if cfg.store == nil {
		cfg.store = store.NewMemory()
	}
	if cfg.logger == nil {
		cfg.logger = slog.Default()
	}
	if cfg.onError == nil {
		cfg.onError = logError
	}
	client := api.NewClient(appID, secret, api.WithHTTPClient(cfg.httpClient), api.WithBaseURL(cfg.baseURL), api.WithTokenURL(cfg.tokenURL))
	runCtx, cancelRun := context.WithCancel(context.Background())
	b := &Bot{
		appID:         appID,
		cfg:           cfg,
		api:           client,
		life:          lifecycle.NewMachine(),
		defaultPlugin: &Plugin{},
		runCtx:        runCtx,
		cancelRun:     cancelRun,
		markerPrefix:  rand.Text() + ":",
	}
	b.appStore = b.area(appArea)
	b.dedupStore = b.area(dedupArea)
	b.onceStore = b.area(onceArea)
	b.triggeredStore = b.area(triggeredArea)
	b.seqStore = b.area(msgseqArea)
	b.plugins = []*pluginRun{b.newPluginRun(b.defaultPlugin, "")}
	return b
}

func logError(c *Ctx, err error) {
	c.Logger().ErrorContext(c, "handle event", "err", err)
}

// AppID 返回机器人的 AppID。
func (b *Bot) AppID() string { return b.appID }

// API 返回这个 Bot 使用的 OpenAPI 客户端。
func (b *Bot) API() *api.Client { return b.api }

// Logger 返回这个 Bot 使用的 slog.Logger。
func (b *Bot) Logger() *slog.Logger { return b.cfg.logger }

// IsSuperUser 报告 openid 是不是 [WithSuperUsers] 设置的超级用户。
func (b *Bot) IsSuperUser(openid string) bool { return slices.Contains(b.cfg.superUsers, openid) }

// Store 返回 Bot 的 Store 里属于应用的区域（前缀 zerino:<AppID>:app:），各 Bot 彼此隔离。
// 直接使用传给 [WithStore] 的原始 Store 时，须避开 zerino: 前缀。
func (b *Bot) Store() store.Store { return b.appStore }

// StoreFor 返回 Bot 的 Store 里名为 name 的独立区域（前缀 zerino:<AppID>:<name>:），供插件库和子包隔离状态。
// flow 和 gateway 包分别占用了 flow 和 gateway。
// name 为空、含冒号，或为保留区域 app、dedup、once、triggered、msgseq 时 panic。
func (b *Bot) StoreFor(name string) store.Store {
	switch name {
	case "":
		panic("zerino: empty store area name")
	case appArea, dedupArea, onceArea, triggeredArea, msgseqArea:
		panic("zerino: store area " + strconv.Quote(name) + " is used by the bot itself")
	}
	if strings.Contains(name, ":") {
		panic("zerino: store area name " + strconv.Quote(name) + " contains a colon")
	}
	return b.area(name)
}

func (b *Bot) area(name string) store.Store {
	return store.WithPrefix(b.cfg.store, "zerino:"+b.appID+":"+name+":")
}

// Detached 返回保留 ctx 的值、不随 ctx 取消且 5 秒超时的子 ctx，用于 handler 取消后仍须完成的收尾写入。
func Detached(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), detachedTimeout)
}

func (b *Bot) register(f func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.life.State() != lifecycle.New {
		panic("zerino: cannot register after Start or Shutdown")
	}
	f()
}

// 持锁切换阶段，确保并发中的注册先完成，之后规则和中间件只读。
func (b *Bot) endRegistration(turn lifecycle.Turn, s lifecycle.State) {
	b.mu.Lock()
	defer b.mu.Unlock()
	turn.Set(s)
}

// Rules 给整个 Bot 加上规则（见 [Rule]），未通过的事件仍会经过事件级中间件，rules 含 nil 时 panic。
func (b *Bot) Rules(rules ...Rule) {
	checkRules(rules)
	b.register(func() { b.rules = append(b.rules, rules...) })
}

// Use 注册事件级中间件，所有通过去重的事件均会经过，先注册的在外层，mw 含 nil 时 panic。
func (b *Bot) Use(mw ...Middleware) {
	checkMiddlewares(mw)
	b.register(func() { b.mws = append(b.mws, mw...) })
}

// UseRoute 注册作用于全部路由的路由级中间件，先注册的在外层，mw 含 nil 时 panic。
func (b *Bot) UseRoute(mw ...Middleware) {
	checkMiddlewares(mw)
	b.register(func() { b.routeMws = append(b.routeMws, mw...) })
}

// OnStart 在 Bot 的默认插件上注册启动钩子，见 [Plugin.OnStart]。
func (b *Bot) OnStart(f func(ctx context.Context, b *Bot) error) { b.defaultPlugin.OnStart(f) }

// OnStop 在 Bot 的默认插件上注册停止钩子，见 [Plugin.OnStop]。
func (b *Bot) OnStop(f func(ctx context.Context, b *Bot) error) { b.defaultPlugin.OnStop(f) }

// Background 在 Bot 的默认插件上加一个后台任务，见 [Plugin.Background]。
func (b *Bot) Background(f func(ctx context.Context, b *Bot)) { b.defaultPlugin.Background(f) }

func begin(ctx context.Context, kind string, wait func(context.Context) (lifecycle.Turn, error)) (lifecycle.Turn, error) {
	turn, err := wait(ctx)
	switch {
	case err == nil:
		return turn, nil
	case errors.Is(err, lifecycle.ErrStopping):
		return turn, ErrStopped
	case errors.Is(err, lifecycle.ErrCalledByOperation):
		return turn, fmt.Errorf("%w: called from a lifecycle hook run by an operation of the same %s", ErrLifecycleBusy, kind)
	}
	return turn, fmt.Errorf("%w: gave up waiting for another %s operation: %w", ErrLifecycleBusy, kind, err)
}

// Start 启动 Bot，先检查 HTTP 路径冲突并获取 access token，再按安装顺序启动插件。
// 任一插件启动失败时，逆序停止已启动的插件并合并返回错误。
// 路径冲突返回包装了 [ErrHTTPPatternConflict] 的错误，已在运行返回 [ErrAlreadyRunning]，已关停或曾启动失败返回包装了 [ErrStopped] 的错误，排队等待期间 ctx 结束返回 [ErrLifecycleBusy]。
func (b *Bot) Start(ctx context.Context) error {
	turn, err := begin(ctx, "bot", b.life.Begin)
	if err != nil {
		return err
	}
	defer turn.End()
	switch turn.State() {
	case lifecycle.Running:
		return ErrAlreadyRunning
	case lifecycle.Stopped:
		return fmt.Errorf("%w: bot %s already shut down or failed to start", ErrStopped, b.appID)
	}
	b.endRegistration(turn, lifecycle.Starting)
	if err := b.start(ctx, turn); err != nil {
		b.cancelRun()
		turn.Set(lifecycle.Stopped)
		return err
	}
	return nil
}

func (b *Bot) start(ctx context.Context, turn lifecycle.Turn) error {
	handler, err := b.compose()
	if err != nil {
		return err
	}
	if _, err := b.api.Token(ctx); err != nil {
		return fmt.Errorf("zerino: start: %w", err)
	}
	for i, run := range b.plugins {
		if err := run.start(ctx, turn); err != nil {
			errs := []error{err}
			hooks := newStopHookCtx(ctx)
			defer hooks.release()
			for _, started := range slices.Backward(b.plugins[:i]) {
				if err := started.stop(turn, hooks); err != nil {
					errs = append(errs, err)
				}
			}
			return errors.Join(errs...)
		}
	}
	b.handler = handler
	b.exec = keyed.New(b.cfg.maxConcurrency, b.cfg.maxQueuedPerSession)
	turn.Set(lifecycle.Running)
	b.cfg.logger.InfoContext(ctx, "bot started", "appid", b.appID)
	return nil
}

// Shutdown 关停 Bot：停止接收新事件与 HTTP 请求，等待在途任务完成，再逆序停止插件（见 [Plugin.OnStop]）。
// ctx 结束后取消在途任务并丢弃尚未执行的排队事件，随后继续等被取消的任务返回，因此不响应取消的 handler 或后台任务会让 Shutdown 一直不返回。
// 收到退出信号时应传入带关停时限的新 ctx，或使用 [Bot.Run]。
//
// 在当前 Bot 的事件 handler、插件 HTTP handler 或后台任务中用其 ctx（或派生 ctx）调用时直接返回错误。
// Bot 未处于运行中时直接返回 nil，未启动的 Bot 关停后无法再启动，排队等待期间 ctx 结束返回 [ErrLifecycleBusy]，其余错误合并自停止钩子。
func (b *Bot) Shutdown(ctx context.Context) error {
	if err := b.selfShutdownError(ctx); err != nil {
		return err
	}
	turn, err := begin(ctx, "bot", b.life.Begin)
	if err != nil {
		return err
	}
	defer turn.End()
	if turn.State() != lifecycle.Running {
		b.endRegistration(turn, lifecycle.Stopped)
		b.defaultPlugin.freeze()
		b.cancelRun()
		return nil
	}
	turn.Set(lifecycle.Stopping)

	b.shutdownCtx.Store(&ctx)
	b.exec.Close()
	wait := func(ctx context.Context) error {
		if err := b.exec.Wait(ctx); err != nil {
			return err
		}
		for _, run := range b.plugins {
			if err := run.calls.Wait(ctx); err != nil {
				return err
			}
		}
		return nil
	}
	if wait(ctx) != nil {
		b.cancelRun()
		stuck := time.AfterFunc(stuckWarnAfter, func() {
			b.cfg.logger.WarnContext(ctx, "handlers are still running after being canceled", "appid", b.appID, "count", b.inFlight.Load())
		})
		_ = wait(context.Background())
		stuck.Stop()
	}
	b.cancelRun()
	if n := b.dropped.Load(); n > 0 {
		b.cfg.logger.ErrorContext(ctx, "queued events dropped", "appid", b.appID, "count", n, "err", ctx.Err())
	}

	hooks := newStopHookCtx(ctx)
	defer hooks.release()
	var errs []error
	for _, run := range slices.Backward(b.plugins) {
		if err := run.stop(turn, hooks); err != nil {
			errs = append(errs, err)
		}
	}
	turn.Set(lifecycle.Stopped)
	b.cfg.logger.InfoContext(ctx, "bot stopped", "appid", b.appID)
	return errors.Join(errs...)
}

func (b *Bot) selfShutdownError(ctx context.Context) error {
	if s, ok := ctx.Value(eventStateKey{}).(*eventState); ok && s.bot == b {
		return errors.New("zerino: event handler cannot shut down its bot")
	}
	if run, ok := ctx.Value(pluginRunKey{}).(*pluginRun); ok && run.bot == b {
		return fmt.Errorf("zerino: background task or HTTP handler of %s cannot shut down its bot", run.plugin.owner())
	}
	return nil
}

func (b *Bot) startable() bool { return b.life.State() == lifecycle.New }

func (b *Bot) stopped() bool { return b.life.State() == lifecycle.Stopped }

// Dispatch 接收一条事件推送，去重后按会话入队异步处理。
// Bot 未运行返回 [ErrNotRunning]，队列满返回 [ErrOverloaded]，重复事件或无法解码的事件丢弃并返回 nil。
// 消息事件按消息 ID 去重（同一消息的 [event.GroupAtMessage] 和 [event.GroupMessage] 仅处理先到的），其他事件按信封事件 ID 去重，对应 ID 为空时跳过去重。
// [Ctx.Raw] 直接引用 p.Data，事件处理完前调用方不能修改 p.Data。
func (b *Bot) Dispatch(ctx context.Context, p *event.Payload) error {
	if b.life.State() != lifecycle.Running {
		return ErrNotRunning
	}

	ev, err := event.Decode(p)
	if err != nil {
		// 无法解码的推送重试仍会失败，直接 ack 丢弃。
		b.cfg.logger.ErrorContext(ctx, "undecodable event dropped", "appid", b.appID, "event_id", p.ID, "event_type", p.Type, "err", err)
		return nil
	}
	// 先算会话再写去重标记，防止 WithSessionKeyFunc panic 时留下孤立标记。
	origin, hasOrigin := event.OriginOf(ev)
	session := b.sessionOf(ev, origin, hasOrigin)
	m, ok, err := b.claim(ctx, ev)
	if err != nil {
		return err
	}
	if !ok {
		b.cfg.logger.DebugContext(ctx, "duplicate event dropped", "appid", b.appID, "event_id", ev.ID(), "event_type", ev.Type())
		return nil
	}
	s := &eventState{bot: b, ev: ev, raw: p.Data, origin: origin, hasOrigin: hasOrigin, session: session}
	err = b.exec.Submit(session, func() { b.handleEvent(s, m) })
	if err == nil {
		return nil
	}
	refused := ErrNotRunning
	if errors.Is(err, keyed.ErrFull) {
		refused = ErrOverloaded
	}
	if rerr := b.release(ctx, m); rerr != nil {
		return errors.Join(refused, rerr)
	}
	return refused
}

func (b *Bot) handleEvent(s *eventState, m marker) {
	// Shutdown 的 ctx 结束后、runCtx 尚未取消前的窗口内轮到的排队事件也要丢弃。
	if stop := b.shutdownCtx.Load(); stop != nil && (*stop).Err() != nil {
		b.dropped.Add(1)
		if err := b.release(b.runCtx, m); err != nil {
			b.cfg.logger.WarnContext(b.runCtx, "release dedup marker", "appid", b.appID, "err", err)
		}
		return
	}
	b.inFlight.Add(1)
	defer b.inFlight.Add(-1)
	ctx, cancel := context.WithTimeout(b.runCtx, b.cfg.handlerTimeout)
	defer cancel()
	s.root = Ctx{ctx: ctx, eventState: s}
	c := &s.root

	stuck := time.AfterFunc(b.cfg.handlerTimeout+stuckWarnAfter, func() {
		if !s.noDeadline.Load() {
			c.Logger().WarnContext(ctx, "handler is still running after its deadline")
		}
	})
	defer stuck.Stop()

	// 放在 defer 中确保 handler 调用 runtime.Goexit 时仍能按失败回应交互。
	returned, succeeded := false, false
	defer func() {
		if !returned {
			c.Logger().ErrorContext(c, "handler exited without returning")
		}
		c.autoRespond(succeeded)
	}()
	err := b.callHandler(c)
	returned, succeeded = true, err == nil
	if err != nil {
		b.cfg.onError(c, err)
	}
}

func (b *Bot) callHandler(c *Ctx) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = &PanicError{Value: r, Stack: debug.Stack()}
		}
	}()
	return b.handler(c)
}

func (b *Bot) sessionOf(ev event.Event, origin event.Origin, hasOrigin bool) string {
	def := defaultSession(ev, origin, hasOrigin)
	if f := b.cfg.sessionKeyFunc; f != nil {
		if s := f(ev, def); s != "" {
			return s
		}
	}
	return def
}
