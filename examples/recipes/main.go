// recipes 演示日志指标、频控冷却、回复窗口兜底、媒体缓存和流式消息节流等应用层写法。
// 环境变量：QQ_APP_ID、QQ_APP_SECRET、可选 QQ_SANDBOX=1（仅单聊）、ADDR（默认 :8080）与 DEBUG_ADDR（默认 127.0.0.1:6060）。
package main

import (
	"context"
	"errors"
	"expvar"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/time/rate"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/webhook"
)

const catURL = "https://example.com/cat.png"

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	httpClient := &http.Client{
		Timeout:   30 * time.Second,
		Transport: limitedTransport{limiter: rate.NewLimiter(20, 20), next: http.DefaultTransport},
	}
	opts := []zerino.Option{zerino.WithLogger(logger), zerino.WithHTTPClient(httpClient)}
	if os.Getenv("QQ_SANDBOX") == "1" {
		opts = append(opts, zerino.WithBaseURL(api.SandboxBaseURL))
	}
	bot := zerino.New(os.Getenv("QQ_APP_ID"), os.Getenv("QQ_APP_SECRET"), opts...)
	bot.Use(logEvents, countEvents)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	commands := zerino.NewPlugin("commands")
	commands.UseRoute(cooldown(3 * time.Second))
	cache := newMediaCache()
	commands.OnCommand("cat").Handle(func(c *zerino.Ctx) error {
		return cache.sendImage(c, catURL)
	})
	commands.OnCommand("ask").Handle(func(c *zerino.Ctx) error {
		answer, err := think(c, c.Route().Args)
		if err != nil {
			return err
		}
		return notify(c, answer)
	})
	commands.OnCommand("chat").Handle(func(c *zerino.Ctx) error {
		s, err := c.Stream(api.StreamMarkdown)
		if err != nil {
			return err
		}
		return streamAnswer(c, s, generate(c, c.Route().Args))
	})
	if err := bot.Install(ctx, commands); err != nil {
		logger.ErrorContext(ctx, "install commands plugin", "err", err)
		os.Exit(1)
	}

	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}
	debugAddr := os.Getenv("DEBUG_ADDR")
	if debugAddr == "" {
		debugAddr = "127.0.0.1:6060"
	}
	mux := http.NewServeMux()
	mux.Handle("POST /callback", webhook.NewHandler(bot))
	err := bot.Run(ctx,
		func(ctx context.Context) error { return bot.ListenAndServe(ctx, addr, mux) },
		func(ctx context.Context) error { return serveDebug(ctx, debugAddr) },
	)
	if err != nil {
		logger.ErrorContext(ctx, "run bot", "err", err)
		os.Exit(1)
	}
}

func serveDebug(ctx context.Context, addr string) error {
	mux := http.NewServeMux()
	mux.Handle("GET /debug/vars", expvar.Handler())
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	stop := context.AfterFunc(ctx, func() { _ = srv.Close() })
	defer stop()
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve debug http: %w", err)
	}
	return nil
}

func think(ctx context.Context, question string) (string, error) {
	select {
	case <-time.After(3 * time.Second):
		return "关于“" + question + "”，我想了想……", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
