// plugin 演示包含命令、定时后台任务和 HTTP 通知接口的插件。
// 环境变量：QQ_APP_ID、QQ_APP_SECRET、NOTIFY_TOKEN、可选 ADDR（默认 :8080）。
package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/message"
	"github.com/DiheMoe/ZerinoBot/rule"
	"github.com/DiheMoe/ZerinoBot/store"
	"github.com/DiheMoe/ZerinoBot/webhook"
)

const maxNotifyBytes = 2000

const groupKey = "notify:group"

func subscribedGroup(ctx context.Context, b *zerino.Bot) (string, error) {
	v, err := b.Store().Get(ctx, groupKey)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return string(v), err
}

func newPlugin() *zerino.Plugin {
	p := zerino.NewPlugin("通知")
	p.OnCommand("订阅通知").Rules(rule.OnlyGroup, rule.OnlyToMe).Handle(func(c *zerino.Ctx) error {
		if err := c.Store().Set(c, groupKey, []byte(c.Origin().GroupOpenID), 0); err != nil {
			return err
		}
		return c.Reply("这个群会收到通知")
	})
	p.Background(remind)
	p.HandleHTTP("POST /webhooks/notify", notify)
	return p
}

func notify(b *zerino.Bot) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxNotifyBytes))
		if err != nil || len(body) == 0 {
			http.Error(w, "the body must be text of 1 to 2000 bytes", http.StatusBadRequest)
			return
		}
		group, err := subscribedGroup(r.Context(), b)
		if err != nil {
			b.Logger().ErrorContext(r.Context(), "read subscription", "appid", b.AppID(), "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		if group == "" {
			http.Error(w, "no group has subscribed", http.StatusConflict)
			return
		}
		if _, err := b.SendProactive(r.Context(), event.Chat{GroupOpenID: group}, message.Text(string(body))); err != nil {
			b.Logger().ErrorContext(r.Context(), "send notification", "appid", b.AppID(), "err", err)
			http.Error(w, "failed to send the notification", http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func remind(ctx context.Context, b *zerino.Bot) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			group, err := subscribedGroup(ctx, b)
			if err != nil {
				b.Logger().ErrorContext(ctx, "read subscription", "appid", b.AppID(), "err", err)
			}
			if group == "" {
				continue
			}
			ok, err := b.ClaimOnce(ctx, "remind", now, time.Hour)
			if err != nil {
				b.Logger().ErrorContext(ctx, "claim reminder", "appid", b.AppID(), "err", err)
			}
			if !ok {
				continue
			}
			if _, err := b.SendProactive(ctx, event.Chat{GroupOpenID: group}, message.Text("坐了一个小时了，起来活动一下吧")); err != nil {
				b.Logger().ErrorContext(ctx, "send reminder", "appid", b.AppID(), "err", err)
			}
		}
	}
}

func newMux(bot *zerino.Bot, token string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("POST /callback", webhook.NewHandler(bot))
	mux.Handle("/", requireToken(token, bot.HTTPHandler()))
	return mux
}

func requireToken(token string, next http.Handler) http.Handler {
	if token == "" {
		panic("requireToken: empty token")
	}
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	token := os.Getenv("NOTIFY_TOKEN")
	if token == "" {
		logger.ErrorContext(ctx, "NOTIFY_TOKEN is not set")
		os.Exit(1)
	}

	bot := zerino.New(os.Getenv("QQ_APP_ID"), os.Getenv("QQ_APP_SECRET"), zerino.WithLogger(logger))
	if err := bot.Install(ctx, newPlugin()); err != nil {
		logger.ErrorContext(ctx, "install plugin", "err", err)
		os.Exit(1)
	}

	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}
	if err := bot.ListenAndServe(ctx, addr, newMux(bot, token)); err != nil {
		logger.ErrorContext(ctx, "run bot", "err", err)
		os.Exit(1)
	}
}
