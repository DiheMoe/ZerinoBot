package zerino

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/internal/lifecycle"
)

// Plugin 封装一组路由、规则、路由级中间件、生命周期钩子、后台任务与 HTTP 路径。
// 用 [NewPlugin] 创建，通过 [Bot.Install] 和 [Bot.Uninstall] 安装与卸载，零值不能安装，可被多个 goroutine 同时使用。
// 首次调用 [Bot.Install] 后即只读，再修改会 panic，同一插件可同时安装到多个 Bot 上。
//
// OnCommand、OnRegex、OnPrefix、OnSuffix、OnKeyword 和 OnFullMatch 匹配消息的 [Ctx.Text]，包含群里未 @ 机器人的消息。
// 仅匹配对机器人说的消息时，配合 [github.com/DiheMoe/ZerinoBot/rule.OnlyToMe] 使用。
type Plugin struct {
	name string

	mu         sync.Mutex
	frozen     bool
	rules      []Rule
	mws        []Middleware
	matchers   []*Matcher
	onStart    []func(context.Context, *Bot) error
	onStop     []func(context.Context, *Bot) error
	background []func(context.Context, *Bot)
	http       []httpRoute
}

// NewPlugin 创建一个名为 name 的插件，name 为空时 panic。
func NewPlugin(name string) *Plugin {
	if name == "" {
		panic("zerino: empty plugin name")
	}
	return &Plugin{name: name}
}

func (p *Plugin) change(f func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.frozen {
		if p.name == "" {
			panic("zerino: cannot register after Start or Shutdown")
		}
		panic("zerino: cannot change plugin " + strconv.Quote(p.name) + " after Install")
	}
	f()
}

func (p *Plugin) freeze() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.frozen = true
}

func (p *Plugin) install() {
	p.freeze()
	for _, m := range p.matchers {
		if m.h == nil {
			if p.name == "" {
				panic(fmt.Sprintf("zerino: a route registered on the Bot has no handler, its patterns are %q", m.patterns))
			}
			panic(fmt.Sprintf("zerino: a route of plugin %q has no handler, its patterns are %q", p.name, m.patterns))
		}
	}
}

// Rules 给插件的所有路由（含后续注册的路由）加上规则，见 [Rule]，rules 含 nil 时 panic。
func (p *Plugin) Rules(rules ...Rule) {
	checkRules(rules)
	p.change(func() { p.rules = append(p.rules, rules...) })
}

// UseRoute 注册插件级路由中间件，位于 [Bot.UseRoute] 之内，先注册的在外层，mw 含 nil 时 panic。
func (p *Plugin) UseRoute(mw ...Middleware) {
	checkMiddlewares(mw)
	p.change(func() { p.mws = append(p.mws, mw...) })
}

// OnStart 注册启动钩子，按注册顺序执行，全部成功后才启动后台任务并开放路由与 HTTP 接口。
// 任一钩子失败时停止插件启动且不运行本插件的停止钩子，失败的钩子返回前须自行释放本插件已创建的资源，f 为 nil 时 panic。
func (p *Plugin) OnStart(f func(ctx context.Context, b *Bot) error) {
	if f == nil {
		panic("zerino: nil start hook")
	}
	p.change(func() { p.onStart = append(p.onStart, f) })
}

// OnStop 注册停止钩子，在后台任务全部返回后按注册逆序执行。
// 若调用方传入的 ctx 已结束，单次停止中的所有插件共用一个新的 5 秒超时 ctx。
// f 为 nil 时 panic。
func (p *Plugin) OnStop(f func(ctx context.Context, b *Bot) error) {
	if f == nil {
		panic("zerino: nil stop hook")
	}
	p.change(func() { p.onStop = append(p.onStop, f) })
}

// Background 注册插件的后台任务，在插件启动后于独立 goroutine 中运行，停止时取消 ctx 并等待其返回。
// 取消 5 秒后仍未返回会记 Warn 日志，其中的 panic 不会被恢复，f 为 nil 时 panic。
func (p *Plugin) Background(f func(ctx context.Context, b *Bot)) {
	if f == nil {
		panic("zerino: nil background task")
	}
	p.change(func() { p.background = append(p.background, f) })
}

func checkRules(rules []Rule) {
	for _, r := range rules {
		if r == nil {
			panic("zerino: nil rule")
		}
	}
}

func checkMiddlewares(mws []Middleware) {
	for _, m := range mws {
		if m == nil {
			panic("zerino: nil middleware")
		}
	}
}

func (p *Plugin) add(kind RouteKind, patterns []string, match matchFunc) *Matcher {
	m := &Matcher{p: p, kind: kind, patterns: patterns, match: match}
	p.change(func() { p.matchers = append(p.matchers, m) })
	return m
}

// OnMessage 注册一条匹配所有消息的路由。
func (p *Plugin) OnMessage() *Matcher {
	return p.add(RouteMessage, nil, func(c *Ctx, _ string) (Route, bool) {
		_, ok := event.MessageOf(c.ev)
		return Route{}, ok
	})
}

// OnCommand 注册命令路由，匹配带有 [WithCommandPrefixes] 前缀且后接空白或结尾的命令名。
// 命令名后面的文字去掉首尾空白后作为 [Route] 的 Args。
// 要让命令名后面不加空白、直接接参数也命中，用 [Matcher.AllowNoSpace]。
// names 为空、含空串或空白字符时 panic。
func (p *Plugin) OnCommand(names ...string) *Matcher {
	names = checkCommandNames(names)
	return p.add(RouteCommand, names, nil)
}

// OnRegex 注册正则路由，匹配结果写入 [Ctx.Route] 的 Submatches，pattern 非法时 panic。
func (p *Plugin) OnRegex(pattern string) *Matcher {
	return p.add(RouteRegex, []string{pattern}, regexMatch(pattern))
}

// OnPrefix 注册前缀路由，prefixes 为空或含空串时 panic。
func (p *Plugin) OnPrefix(prefixes ...string) *Matcher {
	prefixes = checkPatterns("prefix", prefixes)
	return p.add(RoutePrefix, prefixes, firstOf(prefixes, cutPrefix))
}

// OnSuffix 注册后缀路由，suffixes 为空或含空串时 panic。
func (p *Plugin) OnSuffix(suffixes ...string) *Matcher {
	suffixes = checkPatterns("suffix", suffixes)
	return p.add(RouteSuffix, suffixes, firstOf(suffixes, cutSuffix))
}

// OnKeyword 注册关键词路由，keywords 为空或含空串时 panic。
func (p *Plugin) OnKeyword(keywords ...string) *Matcher {
	keywords = checkPatterns("keyword", keywords)
	return p.add(RouteKeyword, keywords, firstOf(keywords, containsKeyword))
}

// OnFullMatch 注册完全匹配路由，texts 为空或含空串时 panic。
func (p *Plugin) OnFullMatch(texts ...string) *Matcher {
	texts = checkPatterns("text", texts)
	return p.add(RouteFullMatch, texts, firstOf(texts, equalText))
}

// Registrar 是可以注册路由的 [Plugin] 或 [Bot]，用于 [On]。
type Registrar interface {
	plugin() *Plugin
}

func (p *Plugin) plugin() *Plugin { return p }

// On 在 r 上注册按具体事件类型 E 匹配的路由，E 为 [event.Event] 时匹配所有事件。
// 处理消息优先使用 OnCommand 或 OnMessage，避免因同消息的 GroupAtMessage 与 GroupMessage 去重而漏接。
func On[E event.Event](r Registrar) *EventMatcher[E] {
	m := r.plugin().add(RouteEvent, []string{reflect.TypeFor[E]().String()}, func(c *Ctx, _ string) (Route, bool) {
		_, ok := c.ev.(E)
		return Route{}, ok
	})
	return &EventMatcher[E]{m: m}
}

// Matcher 配置一条注册中的路由，须以 Handle 收尾，否则插件安装或 Bot 启动时 panic。
// 并发规则与所属 [Plugin] 相同。
type Matcher struct {
	p         *Plugin
	kind      RouteKind
	patterns  []string
	match     matchFunc
	rules     []Rule
	priority  int
	cont      bool
	noTimeout bool
	noSpace   bool
	h         Handler
}

// Rules 给路由加上规则，见 [Rule]，rules 含 nil 时 panic。
func (m *Matcher) Rules(rules ...Rule) *Matcher {
	checkRules(rules)
	m.p.change(func() { m.rules = append(m.rules, rules...) })
	return m
}

// Priority 设置路由优先级（默认 0，数值越小越先匹配，相同时按插件安装与注册顺序）。
func (m *Matcher) Priority(n int) *Matcher {
	m.p.change(func() { m.priority = n })
	return m
}

// Continue 使该路由命中后继续匹配后续路由，多条命中路由的错误合并后交给 [WithOnError]。
func (m *Matcher) Continue() *Matcher {
	m.p.change(func() { m.cont = true })
	return m
}

// NoTimeout 豁免该路由的路由级中间件和 handler 的 [WithHandlerTimeout] 时限，仅在关停或卸载超时时取消。
// 事件级中间件与 [WithOnError] 仍使用事件原始的 Ctx。
func (m *Matcher) NoTimeout() *Matcher {
	m.p.change(func() { m.noTimeout = true })
	return m
}

// AllowNoSpace 让命令路由在命令名后面不加空白、直接接参数时也命中。
// 例如 OnCommand("骰子") 也命中“骰子2d6”，[Route] 的 Args 为“2d6”，NoSpace 为 true。
// 命令前缀与 Args 的规则不变，前缀为 "/" 时“/骰子2d6”同样命中。
// 不是 OnCommand 注册的路由调用时 panic。
//
// 一条消息先按路由表里全部的命令名（包括其他插件的）读出命令，每个命令前缀各读一次，命令名与读法相同的命令路由才会命中：
//   - 去掉命令前缀后的第一个词（到空白或结尾为止）是命令名时，读作这个命令名。
//     因此后接空白的写法优先，有“骰”和“骰子”两条命令时，“骰子 2d6”一定读作“骰子”。
//   - 否则读作开头最长的、打开了 AllowNoSpace 的命令名。
//     例如“记忆”和“记忆添加”都打开时，“记忆添加买牛奶”读作“记忆添加”，参数为“买牛奶”。
//     只有“骰”打开、“骰子”没打开时，“骰子2d6”读作“骰”，参数为“子2d6”。
//
// 读法只取决于有哪些命令名、其中哪些打开了 AllowNoSpace，与路由的优先级、规则和处理结果无关。
// 读出的命令没有路由处理（规则不通过或返回 [SkipRoute]）时，消息照常交给后续的非命令路由，不会改按较短的命令名交给别的命令路由。
// 上例中“记忆添加”的路由跳过“记忆添加买牛奶”时，“记忆”的路由不会收到参数为“添加买牛奶”的消息。
// 没有打开 AllowNoSpace 的路由不受这些规则影响，只在命令名后接空白或结尾时命中。
func (m *Matcher) AllowNoSpace() *Matcher {
	if m.kind != RouteCommand {
		panic("zerino: AllowNoSpace on a route not registered with OnCommand")
	}
	m.p.change(func() { m.noSpace = true })
	return m
}

// Handle 设置路由的 handler，h 为 nil 或重复调用时 panic。
func (m *Matcher) Handle(h Handler) {
	if h == nil {
		panic("zerino: nil handler")
	}
	m.p.change(func() {
		if m.h != nil {
			panic("zerino: Handle called twice")
		}
		m.h = h
	})
}

// EventMatcher 是 [On] 返回的类型安全 [Matcher]，并发规则与所属 [Plugin] 相同。
type EventMatcher[E event.Event] struct {
	m *Matcher
}

// Rules 见 [Matcher.Rules]。
func (em *EventMatcher[E]) Rules(rules ...Rule) *EventMatcher[E] {
	em.m.Rules(rules...)
	return em
}

// Priority 见 [Matcher.Priority]。
func (em *EventMatcher[E]) Priority(n int) *EventMatcher[E] {
	em.m.Priority(n)
	return em
}

// Continue 见 [Matcher.Continue]。
func (em *EventMatcher[E]) Continue() *EventMatcher[E] {
	em.m.Continue()
	return em
}

// NoTimeout 见 [Matcher.NoTimeout]。
func (em *EventMatcher[E]) NoTimeout() *EventMatcher[E] {
	em.m.NoTimeout()
	return em
}

// Handle 设置路由的 handler，h 拿到的 e 就是 [Ctx.Event] 返回的事件。
// h 为 nil 或者已经调用过 Handle 时 panic。
func (em *EventMatcher[E]) Handle(h func(c *Ctx, e E) error) {
	if h == nil {
		panic("zerino: nil handler")
	}
	em.m.Handle(func(c *Ctx) error { return h(c, c.ev.(E)) })
}

// Install 把插件 p 安装到 Bot 上并冻结 p（安装失败亦然），Bot 运行中安装时会同步启动 p。
// HTTP 路径冲突返回包装了 [ErrHTTPPatternConflict] 的错误，同名插件已存在返回 [ErrDuplicatePlugin]，Bot 正在或已经关停返回 [ErrStopped]，排队等待期间 ctx 结束返回 [ErrLifecycleBusy]。
// p 为 nil、非 [NewPlugin] 创建或存在未设 handler 的路由时 panic。
func (b *Bot) Install(ctx context.Context, p *Plugin, opts ...InstallOption) error {
	if p == nil || p.name == "" {
		panic("zerino: plugin not created by NewPlugin")
	}
	p.install()
	var cfg installConfig
	for _, o := range opts {
		o(&cfg)
	}
	turn, err := begin(ctx, "bot", b.life.BeginBeforeStopping)
	if err != nil {
		return err
	}
	defer turn.End()
	st := turn.State()
	for _, run := range b.plugins {
		if run.plugin.name == p.name {
			return fmt.Errorf("%w: %q", ErrDuplicatePlugin, p.name)
		}
	}
	run := b.newPluginRun(p, cfg.httpPrefix)
	if err := checkHTTPConflicts(run, b.plugins); err != nil {
		run.cancelNoTimeout()
		return err
	}
	if st == lifecycle.New {
		b.plugins = append(b.plugins, run)
		return nil
	}
	b.build(run)
	if err := run.start(ctx, turn); err != nil {
		run.cancelNoTimeout()
		return err
	}
	b.plugins = append(b.plugins, run)
	b.table.Store(b.newRouteTable())
	return nil
}

// Uninstall 按指针值从 Bot 上卸载插件 p。
// Bot 运行中时，先摘除 p 的路由和 HTTP 路径，等待在途调用返回（ctx 结束后仅取消 [Matcher.NoTimeout] handler 和 HTTP 请求），再停止 p。
// p 启动的 flow 对话独立于 p 的生命周期。
//
// 未安装返回 [ErrPluginNotInstalled]，Bot 正在或已经关停返回 [ErrStopped]，排队等待期间 ctx 结束返回 [ErrLifecycleBusy]，在 p 自身的路由、HTTP handler 或后台任务中调用返回错误，p 为 nil 时 panic。
func (b *Bot) Uninstall(ctx context.Context, p *Plugin) error {
	if p == nil {
		panic("zerino: nil plugin")
	}
	// 先检查再排队，防止与正在等待该 handler 的 Shutdown 互相阻塞。
	if runningIn(ctx, b, p) {
		return fmt.Errorf("zerino: plugin %q cannot uninstall itself", p.name)
	}
	turn, err := begin(ctx, "bot", b.life.BeginBeforeStopping)
	if err != nil {
		return err
	}
	defer turn.End()
	st := turn.State()
	i := slices.IndexFunc(b.plugins, func(run *pluginRun) bool { return run.plugin == p })
	if i < 0 {
		return fmt.Errorf("%w: this Plugin value named %q", ErrPluginNotInstalled, p.name)
	}
	run := b.plugins[i]
	b.plugins = slices.Delete(b.plugins, i, i+1)
	if st == lifecycle.New {
		run.cancelNoTimeout()
		return nil
	}
	b.table.Store(b.newRouteTable())
	if run.calls.Wait(ctx) != nil {
		run.cancelNoTimeout()
		_ = run.calls.Wait(context.Background())
	}
	hooks := newStopHookCtx(ctx)
	defer hooks.release()
	return run.stop(turn, hooks)
}

type pluginRun struct {
	plugin     *Plugin
	bot        *Bot
	httpPrefix string

	routes       []route
	httpHandlers []http.Handler

	calls *lifecycle.Gate

	noTimeoutCtx    context.Context
	cancelNoTimeout context.CancelFunc

	stopBackground context.CancelFunc
	background     sync.WaitGroup
}

func (b *Bot) newPluginRun(p *Plugin, httpPrefix string) *pluginRun {
	ctx, cancel := context.WithCancel(b.runCtx)
	return &pluginRun{plugin: p, bot: b, httpPrefix: httpPrefix, calls: lifecycle.NewGate(), noTimeoutCtx: ctx, cancelNoTimeout: cancel}
}

func (r *pluginRun) start(ctx context.Context, turn lifecycle.Turn) error {
	for i, f := range r.plugin.onStart {
		if err := turn.Call(ctx, func(ctx context.Context) error { return f(ctx, r.bot) }); err != nil {
			return fmt.Errorf("zerino: start hook %d of %s: %w", i, r.plugin.owner(), err)
		}
	}
	bg, cancel := context.WithCancel(context.WithValue(context.Background(), pluginRunKey{}, r))
	r.stopBackground = cancel
	for _, f := range r.plugin.background {
		r.background.Go(func() { f(bg, r.bot) })
	}
	return nil
}

type pluginRunKey struct{}

func runningIn(ctx context.Context, b *Bot, p *Plugin) bool {
	in := func(run *pluginRun) bool { return run != nil && run.bot == b && run.plugin == p }
	if s, ok := ctx.Value(eventStateKey{}).(*eventState); ok && in(s.running.Load()) {
		return true
	}
	run, _ := ctx.Value(pluginRunKey{}).(*pluginRun)
	return in(run)
}

type stopHookCtx struct {
	ctx      context.Context
	detached context.Context
	cancel   context.CancelFunc
}

func newStopHookCtx(ctx context.Context) *stopHookCtx {
	return &stopHookCtx{ctx: ctx, cancel: func() {}}
}

func (s *stopHookCtx) get() context.Context {
	if s.ctx.Err() == nil {
		return s.ctx
	}
	if s.detached == nil {
		s.detached, s.cancel = context.WithTimeout(context.WithoutCancel(s.ctx), detachedTimeout)
	}
	return s.detached
}

func (s *stopHookCtx) release() { s.cancel() }

func (r *pluginRun) stop(turn lifecycle.Turn, hooks *stopHookCtx) error {
	r.stopBackground()
	r.waitBackground(hooks.ctx)
	var errs []error
	for i, f := range slices.Backward(r.plugin.onStop) {
		if err := turn.Call(hooks.get(), func(ctx context.Context) error { return f(ctx, r.bot) }); err != nil {
			errs = append(errs, fmt.Errorf("zerino: stop hook %d of %s: %w", i, r.plugin.owner(), err))
		}
	}
	r.cancelNoTimeout()
	return errors.Join(errs...)
}

func (r *pluginRun) waitBackground(ctx context.Context) {
	stuck := time.AfterFunc(stuckWarnAfter, func() {
		attrs := []any{"appid", r.bot.appID}
		if r.plugin.name != "" {
			attrs = append(attrs, "plugin", r.plugin.name)
		}
		r.bot.cfg.logger.WarnContext(ctx, "background task is still running after being canceled", attrs...)
	})
	defer stuck.Stop()
	r.background.Wait()
}

func (b *Bot) plugin() *Plugin { return b.defaultPlugin }

// OnMessage 在 Bot 的默认插件上注册路由，见 [Plugin.OnMessage]。
func (b *Bot) OnMessage() *Matcher { return b.defaultPlugin.OnMessage() }

// OnCommand 在 Bot 的默认插件上注册路由，见 [Plugin.OnCommand]。
func (b *Bot) OnCommand(names ...string) *Matcher { return b.defaultPlugin.OnCommand(names...) }

// OnRegex 在 Bot 的默认插件上注册路由，见 [Plugin.OnRegex]。
func (b *Bot) OnRegex(pattern string) *Matcher { return b.defaultPlugin.OnRegex(pattern) }

// OnPrefix 在 Bot 的默认插件上注册路由，见 [Plugin.OnPrefix]。
func (b *Bot) OnPrefix(prefixes ...string) *Matcher { return b.defaultPlugin.OnPrefix(prefixes...) }

// OnSuffix 在 Bot 的默认插件上注册路由，见 [Plugin.OnSuffix]。
func (b *Bot) OnSuffix(suffixes ...string) *Matcher { return b.defaultPlugin.OnSuffix(suffixes...) }

// OnKeyword 在 Bot 的默认插件上注册路由，见 [Plugin.OnKeyword]。
func (b *Bot) OnKeyword(keywords ...string) *Matcher { return b.defaultPlugin.OnKeyword(keywords...) }

// OnFullMatch 在 Bot 的默认插件上注册路由，见 [Plugin.OnFullMatch]。
func (b *Bot) OnFullMatch(texts ...string) *Matcher { return b.defaultPlugin.OnFullMatch(texts...) }
