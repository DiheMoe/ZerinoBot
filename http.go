package zerino

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/DiheMoe/ZerinoBot/internal/lifecycle"
)

// ErrHTTPPatternConflict 表示插件的 HTTP 路径与同 Bot 上其他路径冲突，可用 [WithHTTPPrefix] 避开。
var ErrHTTPPatternConflict = errors.New("zerino: HTTP pattern conflict")

type httpRoute struct {
	pattern string
	h       func(b *Bot) http.Handler
}

// HandleHTTP 为插件注册匹配 pattern 的 HTTP handler，pattern 语法与 [http.ServeMux] 相同。
// 插件安装在多个 Bot 上时，h 会在各 Bot 启动或热安装时（启动钩子之前）分别调用一次。
// 需配合 [Bot.HTTPHandler] 挂到外部 HTTP 服务，长连接 handler 应在 r.Context() 结束时返回以配合关停和卸载。
// handler 的 panic 由外部 HTTP 服务处理，不会交给 [WithOnError]。
//
// pattern 非法、与本插件已有路径冲突或 h 为 nil 时 panic，h 返回 nil 时在 Start 或 Install 中 panic。
func (p *Plugin) HandleHTTP(pattern string, h func(b *Bot) http.Handler) {
	if h == nil {
		panic("zerino: nil HTTP handler func")
	}
	http.NewServeMux().Handle(pattern, http.NotFoundHandler())
	p.change(func() {
		for _, r := range p.http {
			if conflicts(r.pattern, pattern) {
				panic(fmt.Sprintf("zerino: HTTP pattern %q conflicts with %q of %s", pattern, r.pattern, p.owner()))
			}
		}
		p.http = append(p.http, httpRoute{pattern: pattern, h: h})
	})
}

// HandleHTTP 在 Bot 的默认插件上注册 HTTP 路径，见 [Plugin.HandleHTTP]。
func (b *Bot) HandleHTTP(pattern string, h func(b *Bot) http.Handler) {
	b.defaultPlugin.HandleHTTP(pattern, h)
}

func (p *Plugin) owner() string {
	if p.name == "" {
		return "the Bot"
	}
	return "plugin " + strconv.Quote(p.name)
}

func conflicts(a, b string) (conflict bool) {
	mux := http.NewServeMux()
	mux.Handle(a, http.NotFoundHandler())
	defer func() { conflict = recover() != nil }()
	mux.Handle(b, http.NotFoundHandler())
	return false
}

// InstallOption 修改单次 [Bot.Install] 的安装配置。
type InstallOption func(*installConfig)

type installConfig struct {
	httpPrefix string
}

// WithHTTPPrefix 为插件的所有 HTTP 路径加上前缀 prefix（保留方法与主机名），空串表示不加前缀。
// 非空 prefix 须以 / 开头且不以 / 结尾，不含 .、..、{、} 及空白字符，否则 panic。
func WithHTTPPrefix(prefix string) InstallOption {
	if prefix != "" && !validHTTPPrefix(prefix) {
		panic("zerino: invalid HTTP prefix " + strconv.Quote(prefix) + ", want a path like /hooks")
	}
	return func(c *installConfig) { c.httpPrefix = prefix }
}

func validHTTPPrefix(prefix string) bool {
	return strings.HasPrefix(prefix, "/") && !strings.HasSuffix(prefix, "/") && path.Clean(prefix) == prefix &&
		!strings.ContainsAny(prefix, "{}") && !strings.ContainsFunc(prefix, unicode.IsSpace)
}

func (r *pluginRun) httpRoutes() []httpRoute {
	r.plugin.mu.Lock()
	routes := slices.Clone(r.plugin.http)
	r.plugin.mu.Unlock()
	for i, route := range routes {
		j := strings.IndexByte(route.pattern, '/')
		routes[i].pattern = route.pattern[:j] + r.httpPrefix + route.pattern[j:]
	}
	return routes
}

func checkHTTPConflicts(run *pluginRun, others []*pluginRun) error {
	routes := run.httpRoutes()
	for _, other := range others {
		for _, o := range other.httpRoutes() {
			for _, r := range routes {
				if conflicts(o.pattern, r.pattern) {
					return fmt.Errorf("%w: %q of %s and %q of %s", ErrHTTPPatternConflict, r.pattern, run.plugin.owner(), o.pattern, other.plugin.owner())
				}
			}
		}
	}
	return nil
}

func newHTTPMux(plugins []*pluginRun) *http.ServeMux {
	mux := http.NewServeMux()
	for _, run := range plugins {
		for i, r := range run.httpRoutes() {
			mux.Handle(r.pattern, run.serveHTTP(run.httpHandlers[i]))
		}
	}
	return mux
}

func (r *pluginRun) serveHTTP(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !r.calls.Enter() {
			// 插件正在卸载或 Bot 正在关停，重新分派到当前路由表以返回 404 或 503。
			r.bot.serveHTTP(w, req)
			return
		}
		defer r.calls.Leave()
		r.bot.inFlight.Add(1)
		defer r.bot.inFlight.Add(-1)
		ctx, cancel := context.WithCancel(context.WithValue(req.Context(), pluginRunKey{}, r))
		defer cancel()
		stop := context.AfterFunc(r.noTimeoutCtx, cancel)
		defer stop()
		h.ServeHTTP(w, req.WithContext(ctx))
	})
}

// HTTPHandler 返回聚合 Bot 及所有已安装插件路径的 http.Handler，Bot 未运行时返回 503，无匹配返回 404。
// 若需鉴权，由应用在外层包装或在插件 handler 内检查。
// 用 http.StripPrefix 挂载到子前缀时，ServeMux 补斜杠重定向的 Location 会缺少该前缀。
func (b *Bot) HTTPHandler() http.Handler { return http.HandlerFunc(b.serveHTTP) }

func (b *Bot) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if b.life.State() != lifecycle.Running {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	b.table.Load().http.ServeHTTP(w, r)
}
