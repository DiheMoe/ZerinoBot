package zerino

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/DiheMoe/ZerinoBot/internal/lifecycle"
)

// 配合 5 秒停止钩子与 5 秒取消宽限，整体贴合默认 30 秒优雅退出窗口。
const shutdownTimeout = 20 * time.Second

// Run 启动 b 并并发运行所有 serve，直到 ctx 结束或任一 serve 返回，随后等待所有 serve 退出并关停 b。
// 关停用的 ctx 在 ctx 结束或首个 serve 返回 20 秒后到期（等待 serve 退出的时间计入其中），到期后的规则见 [Bot.Shutdown]。
// b 已在运行时仅运行 serve 而不关停 b，因此可在 serve 中嵌套调用 [Bot.ListenAndServe] 或 gateway.Run。
// serve 因 ctx 取消正常退出时应返回 nil，含 nil serve 时 panic。
// 合并返回所有 serve 与关停阶段的错误。
func (b *Bot) Run(ctx context.Context, serve ...func(ctx context.Context) error) error {
	checkServe(serve)
	err := b.Start(ctx)
	if errors.Is(err, ErrAlreadyRunning) {
		return lifecycle.Serve(ctx, serve)
	}
	if err != nil {
		return err
	}
	return lifecycle.ServeThenStop(ctx, shutdownTimeout, serve, b.Shutdown)
}

// ListenAndServe 先监听 addr，再通过 [Bot.Run] 用 h 提供 HTTP 服务直到 ctx 结束。
// 退出时先等待在途 HTTP 请求最多 5 秒，再关停由本次启动的 b。
func (b *Bot) ListenAndServe(ctx context.Context, addr string, h http.Handler) (err error) {
	srv, err := listenHTTP(ctx, addr, h)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, srv.close()) }()
	return b.Run(ctx, srv.serve)
}

// Run 启动 m 并并发运行所有 serve，规则与 [Bot.Run] 相同。
// 个别 Bot 启动失败时记录 Error 日志并照常运行其余 Bot。
// 任一 serve 返回都会触发关停整个 m，单 Bot 专属的 serve 退出前应自行记日志并等待 ctx 结束。
func (m *Manager) Run(ctx context.Context, serve ...func(ctx context.Context) error) error {
	checkServe(serve)
	failed, err := m.start(ctx)
	for _, f := range failed {
		f.bot.cfg.logger.ErrorContext(ctx, "start bot", "appid", f.bot.appID, "err", f.err)
	}
	if errors.Is(err, ErrAlreadyRunning) {
		return lifecycle.Serve(ctx, serve)
	}
	if err != nil {
		return err
	}
	return lifecycle.ServeThenStop(ctx, shutdownTimeout, serve, m.Shutdown)
}

// ListenAndServe 先监听 addr，再通过 [Manager.Run] 用 h 提供 HTTP 服务，其余规则与 [Bot.ListenAndServe] 相同。
func (m *Manager) ListenAndServe(ctx context.Context, addr string, h http.Handler) (err error) {
	srv, err := listenHTTP(ctx, addr, h)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, srv.close()) }()
	return m.Run(ctx, srv.serve)
}

func checkServe(serve []func(context.Context) error) {
	for _, f := range serve {
		if f == nil {
			panic("zerino: nil serve function")
		}
	}
}

const (
	readHeaderTimeout = 10 * time.Second
	idleTimeout       = 3 * time.Minute
	drainTimeout      = 5 * time.Second
)

// httpServer 是已在监听的 HTTP 服务，最多调用一次 serve，结束时必须调用 close。
type httpServer struct {
	srv *http.Server
	ln  net.Listener
}

func listenHTTP(ctx context.Context, addr string, h http.Handler) (*httpServer, error) {
	if addr == "" {
		addr = ":http"
	}
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("zerino: listen: %w", err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: readHeaderTimeout, IdleTimeout: idleTimeout}
	return &httpServer{srv: srv, ln: ln}, nil
}

// serve 运行 HTTP 服务直到 ctx 结束或出错，随后在 drainTimeout 内优雅关停。
func (s *httpServer) serve(ctx context.Context) error {
	done := make(chan error, 1)
	go func() { done <- s.srv.Serve(s.ln) }()
	var serveErr error
	select {
	case serveErr = <-done:
	case <-ctx.Done():
	}
	drainCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), drainTimeout)
	defer cancel()
	srvErr := s.srv.Shutdown(drainCtx)
	if serveErr == nil {
		serveErr = <-done
	}
	var errs []error
	if !errors.Is(serveErr, http.ErrServerClosed) {
		errs = append(errs, fmt.Errorf("zerino: serve http: %w", serveErr))
	}
	if srvErr != nil && !errors.Is(srvErr, context.DeadlineExceeded) {
		errs = append(errs, fmt.Errorf("zerino: shut down http server: %w", srvErr))
	}
	return errors.Join(errs...)
}

// close 关闭剩余连接或未启动 serve 时的监听套接字。
func (s *httpServer) close() error {
	err := s.ln.Close()
	if errors.Is(err, net.ErrClosed) {
		err = nil
	}
	return errors.Join(err, s.srv.Close())
}
