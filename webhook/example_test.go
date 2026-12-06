package webhook_test

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/webhook"
)

func ExampleNewHandler() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	bot := zerino.New("app-id", "app-secret")
	bot.OnCommand("ping").Handle(func(c *zerino.Ctx) error {
		return c.Reply("pong")
	})
	mux := http.NewServeMux()
	mux.Handle("POST /callback", webhook.NewHandler(bot))
	if err := bot.ListenAndServe(ctx, ":8080", mux); err != nil {
		log.Fatal(err)
	}
}

// 单进程多机器人共用回调地址，按 X-Bot-Appid 分发给对应 Bot。
func ExampleNewMultiHandler() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	m := zerino.NewManager()
	for appID, secret := range map[string]string{"app-id-1": "secret-1", "app-id-2": "secret-2"} {
		if err := m.Register(ctx, zerino.New(appID, secret)); err != nil {
			log.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	mux.Handle("POST /callback", webhook.NewMultiHandler(m.Bot))
	if err := m.ListenAndServe(ctx, ":8080", mux); err != nil {
		log.Fatal(err)
	}
}
