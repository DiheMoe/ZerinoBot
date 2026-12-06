// echo 演示基础命令、生命周期钩子与优雅关停。
// 环境变量：QQ_APP_ID、QQ_APP_SECRET、可选 QQ_SANDBOX=1（仅单聊）、ADDR（默认 :8080）、BLOCKLIST_FILE 与 OPERATOR_OPENID。
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/message"
	"github.com/DiheMoe/ZerinoBot/webhook"
)

type config struct {
	blocklistFile  string
	operatorOpenID string
}

func setup(bot *zerino.Bot, cfg config) {
	var blocked []string
	if cfg.blocklistFile != "" {
		bot.OnStart(func(context.Context, *zerino.Bot) error {
			data, err := os.ReadFile(cfg.blocklistFile)
			if err != nil {
				return fmt.Errorf("load blocklist: %w", err)
			}
			blocked = strings.Fields(string(data))
			return nil
		})
	}
	bot.OnCommand("echo").Handle(func(c *zerino.Ctx) error {
		text := c.Route().Args
		if text == "" {
			return c.Reply("用法：echo 要复读的内容")
		}
		if slices.ContainsFunc(blocked, func(w string) bool { return strings.Contains(text, w) }) {
			return c.Reply("这句话我不复读")
		}
		// 过滤平台标签以防管理员机器人复读 <qqbot-at-everyone />。
		if strings.Contains(text, "<qqbot-") {
			return c.Reply("这句话我不复读")
		}
		return c.Reply(text)
	})
	zerino.On[*event.GroupMemberAdd](bot).Handle(func(c *zerino.Ctx, _ *event.GroupMemberAdd) error {
		return c.Reply("欢迎新成员")
	})
	if cfg.operatorOpenID != "" {
		bot.OnStop(func(ctx context.Context, b *zerino.Bot) error {
			_, err := b.SendProactive(ctx, event.Chat{UserOpenID: cfg.operatorOpenID}, message.Text("echo 已经下线"))
			if err != nil {
				return fmt.Errorf("notify operator: %w", err)
			}
			return nil
		})
	}
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	opts := []zerino.Option{zerino.WithLogger(logger)}
	if os.Getenv("QQ_SANDBOX") == "1" {
		opts = append(opts, zerino.WithBaseURL(api.SandboxBaseURL))
	}
	bot := zerino.New(os.Getenv("QQ_APP_ID"), os.Getenv("QQ_APP_SECRET"), opts...)
	setup(bot, config{blocklistFile: os.Getenv("BLOCKLIST_FILE"), operatorOpenID: os.Getenv("OPERATOR_OPENID")})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// 收到首个退出信号后恢复默认信号处理，二次发信号可强制退出。
	context.AfterFunc(ctx, stop)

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
