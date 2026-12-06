// buttons 演示带回调按钮的消息和交互处理（需在开放平台后台订阅交互事件）。
// 环境变量：QQ_APP_ID、QQ_APP_SECRET、可选 QQ_SANDBOX=1（仅单聊）与 ADDR（默认 :8080）。
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/message"
	"github.com/DiheMoe/ZerinoBot/webhook"
)

const dinnerPrefix = "dinner:"

func setup(bot *zerino.Bot) {
	bot.OnCommand("吃什么").Handle(func(c *zerino.Ctx) error {
		m := message.Markdown("今晚吃什么？").WithKeyboard(&message.Keyboard{
			Rows: []message.Row{{Buttons: []message.Button{
				message.CallbackButton("火锅", dinnerPrefix+"火锅"),
				message.CallbackButton("烧烤", dinnerPrefix+"烧烤"),
			}}},
		})
		_, err := c.ReplyMessage(m)
		return err
	})
	zerino.On[*event.Interaction](bot).Handle(func(c *zerino.Ctx, e *event.Interaction) error {
		dish, ok := strings.CutPrefix(e.Data.Resolved.ButtonData, dinnerPrefix)
		if !ok {
			return nil
		}
		return c.Reply("你选了" + dish)
	})
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	opts := []zerino.Option{zerino.WithLogger(logger)}
	if os.Getenv("QQ_SANDBOX") == "1" {
		opts = append(opts, zerino.WithBaseURL(api.SandboxBaseURL))
	}
	bot := zerino.New(os.Getenv("QQ_APP_ID"), os.Getenv("QQ_APP_SECRET"), opts...)
	setup(bot)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}
	mux := http.NewServeMux()
	mux.Handle("POST /callback", webhook.NewHandler(bot))
	if err := bot.ListenAndServe(ctx, addr, mux); err != nil {
		logger.ErrorContext(ctx, "run bot", "err", err)
		os.Exit(1)
	}
}
