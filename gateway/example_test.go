package gateway_test

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/gateway"
)

// 用 WebSocket 运行机器人，收到退出信号后按顺序关停。
func ExampleRun() {
	bot := zerino.New(os.Getenv("QQ_APP_ID"), os.Getenv("QQ_APP_SECRET"))
	bot.OnCommand("ping").Handle(func(c *zerino.Ctx) error {
		return c.Reply("pong")
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := gateway.Run(ctx, bot); err != nil {
		slog.ErrorContext(ctx, "run gateway", "err", err)
	}
}
