package zerino

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/DiheMoe/ZerinoBot/event"
)

// Handler 处理一个事件，返回的错误（[SkipRoute] 除外）交给 [WithOnError]。
type Handler func(c *Ctx) error

// SkipRoute 由路由 handler 返回，表示放弃处理并继续匹配后续路由，恢复 [Ctx.Route] 到本路由之前的值。
// 用 errors.Is 判定，不交给 [WithOnError]，事件级中间件返回它时仍按普通错误处理。
var SkipRoute = errors.New("zerino: skip route")

// Middleware 包装 Handler，在前后执行额外逻辑。
// 事件级中间件在 Bot 启动时调用一次，路由级中间件在 Bot 启动或热安装插件时为每条路由各调用一次。
type Middleware func(next Handler) Handler

// Rule 在匹配事件时返回 true 表示通过。
// [Bot.Rules] 在路由匹配前检查，插件规则与路由规则在命中匹配条件后依次检查，此时 [Ctx.Route] 已设为当前路由。
// 内置规则见 [github.com/DiheMoe/ZerinoBot/rule]。
type Rule func(c *Ctx) bool

// RouteKind 是路由的匹配种类。
type RouteKind int

// 路由种类常量。
const (
	RouteMessage   RouteKind = iota + 1 // OnMessage
	RouteCommand                        // OnCommand
	RouteRegex                          // OnRegex
	RoutePrefix                         // OnPrefix
	RouteSuffix                         // OnSuffix
	RouteKeyword                        // OnKeyword
	RouteFullMatch                      // OnFullMatch
	RouteEvent                          // On
)

// Route 描述命中的路由信息，其中的切片为只读引用。
type Route struct {
	Kind       RouteKind
	Plugin     string   // 所属插件名，直接注册在 Bot 上的为空
	Patterns   []string // 注册时的匹配项，On 路由为事件类型名，OnMessage 为空
	Matched    string   // 命中的命令名、前缀、后缀、关键词或完全匹配文本
	Args       string   // 命令、前缀或后缀去除匹配部分和首尾空白后的剩余文本
	Submatches []string // 正则匹配结果
	NoSpace    bool     // 命令名后面直接接着参数、中间没有空白，只出现在打开了 [Matcher.AllowNoSpace] 的命令路由上
}

// matchFunc 判断事件是否命中路由，text 为 [Ctx.Text]，由 routeEvent 每个事件只算一次。
// 命令路由没有 matchFunc，由 [route.matchCommand] 对照整张路由表读出的命令判定。
type matchFunc func(c *Ctx, text string) (Route, bool)

func cutPrefix(text, prefix string) (string, bool) {
	rest, ok := strings.CutPrefix(text, prefix)
	return strings.TrimSpace(rest), ok
}

func cutSuffix(text, suffix string) (string, bool) {
	rest, ok := strings.CutSuffix(text, suffix)
	return strings.TrimSpace(rest), ok
}

func containsKeyword(text, keyword string) (string, bool) { return "", strings.Contains(text, keyword) }

func equalText(text, s string) (string, bool) { return "", text == s }

func firstOf(patterns []string, cut func(text, pattern string) (args string, ok bool)) matchFunc {
	return func(_ *Ctx, text string) (Route, bool) {
		for _, p := range patterns {
			if args, ok := cut(text, p); ok {
				return Route{Matched: p, Args: args}, true
			}
		}
		return Route{}, false
	}
}

func regexMatch(pattern string) matchFunc {
	re := regexp.MustCompile(pattern)
	lit, fold := "", false
	// 以字面量开头的正则 regexp 自己会先找这个前缀，无需再预筛。
	if prefix, _ := re.LiteralPrefix(); prefix == "" {
		lit, fold = requiredLiteral(pattern)
	}
	return func(_ *Ctx, text string) (Route, bool) {
		if lit != "" && !containsLiteral(text, lit, fold) {
			return Route{}, false
		}
		m := re.FindStringSubmatch(text)
		return Route{Submatches: m}, m != nil
	}
}

func checkPatterns(what string, patterns []string) []string {
	if len(patterns) == 0 {
		panic("zerino: no " + what + " given")
	}
	for _, p := range patterns {
		if p == "" {
			panic("zerino: empty " + what)
		}
	}
	return slices.Clone(patterns)
}

func checkCommandNames(names []string) []string {
	names = checkPatterns("command name", names)
	for _, name := range names {
		if strings.IndexFunc(name, unicode.IsSpace) >= 0 {
			panic("zerino: invalid command name " + strconv.Quote(name))
		}
	}
	return names
}

type route struct {
	info      Route
	plugin    *pluginRun
	match     matchFunc
	text      bool // 只匹配消息事件
	noSpace   bool // 命令名后面可以直接接参数
	rules     []Rule
	priority  int
	cont      bool
	noTimeout bool
	h         Handler
}

type routeTable struct {
	routes []route
	index  routeIndex
	http   *http.ServeMux
}

// 每个插件只组装一次，供后续热插拔重建路由表复用，确保路由级中间件和 HTTP handler 工厂只初始化一次。
func (b *Bot) build(run *pluginRun) {
	p := run.plugin
	run.routes = make([]route, 0, len(p.matchers))
	for _, m := range p.matchers {
		run.routes = append(run.routes, route{
			info:      Route{Kind: m.kind, Plugin: p.name, Patterns: m.patterns},
			plugin:    run,
			match:     m.match,
			text:      m.kind != RouteMessage && m.kind != RouteEvent,
			noSpace:   m.noSpace,
			rules:     slices.Concat(p.rules, m.rules),
			priority:  m.priority,
			cont:      m.cont,
			noTimeout: m.noTimeout,
			h:         chain(b.routeMws, chain(p.mws, m.h)),
		})
	}
	run.httpHandlers = make([]http.Handler, 0, len(p.http))
	for _, r := range p.http {
		h := r.h(b)
		if h == nil {
			panic(fmt.Sprintf("zerino: the HTTP handler func of %q of %s returned nil", r.pattern, p.owner()))
		}
		run.httpHandlers = append(run.httpHandlers, h)
	}
}

func (b *Bot) newRouteTable() *routeTable {
	var routes []route
	for _, run := range b.plugins {
		routes = append(routes, run.routes...)
	}
	slices.SortStableFunc(routes, func(x, y route) int { return cmp.Compare(x.priority, y.priority) })
	return &routeTable{routes: routes, index: newRouteIndex(routes), http: newHTTPMux(b.plugins)}
}

func (b *Bot) compose() (Handler, error) {
	b.defaultPlugin.install()
	if err := checkHTTPConflicts(b.plugins[0], b.plugins[1:]); err != nil {
		return nil, err
	}
	for _, run := range b.plugins {
		b.build(run)
	}
	b.table.Store(b.newRouteTable())
	return chain(b.mws, b.routeEvent), nil
}

func (b *Bot) routeEvent(c *Ctx) error {
	if !allPass(c, b.rules) {
		return nil
	}
	_, isMsg := event.MessageOf(c.ev)
	var text string
	if isMsg {
		text = c.Text()
	}
	t := b.table.Load()
	// 按路由表顺序合并两路下标：索引筛出的候选（通常只有几条）和必须逐条检查的路由。
	var buf [16]int32
	var readBuf [2]commandRead
	cands, reads := buf[:0], readBuf[:0]
	if isMsg {
		cands, reads = t.index.candidates(cands, reads, b.cfg.commandPrefixes, text)
	}
	scan := t.index.scan
	var errs []error
	for j := 0; ; {
		var i int32
		if len(cands) > 0 && (j == len(scan) || cands[0] < scan[j]) {
			i, cands = cands[0], cands[1:]
		} else if j < len(scan) {
			i = scan[j]
			j++
		} else {
			return joinRouteErrors(errs)
		}
		r := &t.routes[i]
		if r.text && !isMsg {
			continue
		}
		var m Route
		var ok bool
		if r.info.Kind == RouteCommand {
			m, ok = r.matchCommand(reads)
		} else {
			m, ok = r.match(c, text)
		}
		if !ok {
			continue
		}
		// hit 的地址会存入 Ctx，命中后再复制，避免每条未命中的路由都在堆上分配。
		hit := m
		hit.Kind, hit.Plugin, hit.Patterns = r.info.Kind, r.info.Plugin, r.info.Patterns
		handled, err := r.call(c, &hit)
		if !handled {
			continue
		}
		if err != nil {
			errs = append(errs, err)
		}
		if !r.cont {
			return joinRouteErrors(errs)
		}
	}
}

// matchCommand 在消息读出的命令 reads 里找本路由的命令名，先按命令名的注册顺序，再按命令前缀的顺序。
func (r *route) matchCommand(reads []commandRead) (Route, bool) {
	for _, name := range r.info.Patterns {
		for _, read := range reads {
			if read.name == name && (!read.noSpace || r.noSpace) {
				return Route{Matched: name, Args: read.args, NoSpace: read.noSpace}, true
			}
		}
	}
	return Route{}, false
}

func joinRouteErrors(errs []error) error {
	if len(errs) == 1 {
		return errs[0]
	}
	return errors.Join(errs...)
}

func (r *route) call(c *Ctx, hit *Route) (handled bool, err error) {
	if !r.plugin.calls.Enter() {
		return false, nil
	}
	defer r.plugin.calls.Leave()
	c.running.Store(r.plugin)
	defer c.running.Store(nil)
	prev := c.matched.Swap(hit)
	if !allPass(c, r.rules) {
		c.matched.Store(prev)
		return false, nil
	}
	err = r.run(c)
	if errors.Is(err, SkipRoute) {
		c.matched.Store(prev)
		return false, nil
	}
	return true, err
}

func (r *route) run(c *Ctx) error {
	if !r.noTimeout {
		return r.h(c)
	}
	c.noDeadline.Store(true)
	defer c.noDeadline.Store(false)
	ctx, cancel := context.WithCancel(context.WithoutCancel(c))
	defer cancel()
	stop := context.AfterFunc(r.plugin.noTimeoutCtx, cancel)
	defer stop()
	return r.h(c.WithContext(ctx))
}

func allPass(c *Ctx, rules []Rule) bool {
	for _, r := range rules {
		if !r(c) {
			return false
		}
	}
	return true
}

func chain(mws []Middleware, h Handler) Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}
