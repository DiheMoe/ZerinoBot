// websocket 演示通过 WebSocket 网关接收事件（适合单实例运行）。
// 环境变量：QQ_APP_ID、QQ_APP_SECRET。
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/gateway"
	"github.com/DiheMoe/ZerinoBot/message"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	bot := zerino.New(os.Getenv("QQ_APP_ID"), os.Getenv("QQ_APP_SECRET"), zerino.WithLogger(logger))
	bot.OnCommand("echo").Handle(func(c *zerino.Ctx) error {
		if c.Route().Args == "" {
			return c.Reply("用法：echo 要复读的内容")
		}
		return c.Reply(message.EscapeTags(c.Route().Args))
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := gateway.Run(ctx, bot); err != nil {
		logger.ErrorContext(ctx, "run gateway", "err", err)
		os.Exit(1)
	}
}
