// otel 演示使用 OpenTelemetry 追踪事件处理与 OpenAPI 调用。
// 环境变量：QQ_APP_ID、QQ_APP_SECRET、可选 QQ_SANDBOX=1（仅单聊）与 ADDR（默认 :8080）。
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/stdout/stdouttrace"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/webhook"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	exporter, err := stdouttrace.New(stdouttrace.WithPrettyPrint())
	if err != nil {
		logger.ErrorContext(context.Background(), "create exporter", "err", err)
		os.Exit(1)
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter))
	tracer := tp.Tracer("github.com/DiheMoe/ZerinoBot/examples/otel")

	httpClient := &http.Client{
		Timeout:   30 * time.Second,
		Transport: otelhttp.NewTransport(http.DefaultTransport, otelhttp.WithTracerProvider(tp)),
	}
	opts := []zerino.Option{zerino.WithLogger(logger), zerino.WithHTTPClient(httpClient)}
	if os.Getenv("QQ_SANDBOX") == "1" {
		opts = append(opts, zerino.WithBaseURL(api.SandboxBaseURL))
	}
	bot := zerino.New(os.Getenv("QQ_APP_ID"), os.Getenv("QQ_APP_SECRET"), opts...)
	bot.Use(traceEvents(tracer))
	bot.OnCommand("ping").Handle(func(c *zerino.Ctx) error {
		return c.Reply("pong")
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}
	mux := http.NewServeMux()
	mux.Handle("POST /callback", webhook.NewHandler(bot))
	runErr := bot.ListenAndServe(ctx, addr, mux)
	if runErr != nil {
		logger.ErrorContext(ctx, "run bot", "err", runErr)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := tp.Shutdown(shutdownCtx); err != nil {
		logger.ErrorContext(shutdownCtx, "shutdown tracer provider", "err", err)
	}
	if runErr != nil {
		os.Exit(1)
	}
}

func traceEvents(tracer trace.Tracer) zerino.Middleware {
	return func(next zerino.Handler) zerino.Handler {
		return func(c *zerino.Ctx) error {
			ctx, span := tracer.Start(c, "zerino "+c.Event().Type(), trace.WithAttributes(
				attribute.String("zerino.appid", c.AppID()),
				attribute.String("zerino.session", c.SessionKey()),
				attribute.String("zerino.event_id", c.Event().ID()),
			))
			defer span.End()
			err := next(c.WithContext(ctx))
			if r := c.Route(); r.Kind != 0 {
				span.SetAttributes(attribute.StringSlice("zerino.route", r.Patterns))
			}
			if err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
			}
			return err
		}
	}
}
