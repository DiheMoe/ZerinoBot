// multitenant 演示单进程托管多机器人并支持 SIGHUP 热重载凭证文件。
// 环境变量：BOTS_FILE（默认 bots.json）、可选 REDIS_ADDR 与 ADDR（默认 :8080）。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/redisstore"
	"github.com/DiheMoe/ZerinoBot/webhook"
)

const reloadTimeout = 30 * time.Second

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.ErrorContext(context.Background(), "exit", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)

	opts := []zerino.Option{zerino.WithLogger(logger)}
	if addr := os.Getenv("REDIS_ADDR"); addr != "" {
		rdb := redis.NewClient(&redis.Options{Addr: addr})
		defer rdb.Close()
		opts = append(opts, zerino.WithStore(redisstore.New(rdb)))
	}
	path := os.Getenv("BOTS_FILE")
	if path == "" {
		path = "bots.json"
	}

	m := zerino.NewManager()
	f := &fleet{m: m, opts: opts, commands: newCommands(), logger: logger, secrets: make(map[string]string)}
	creds, err := load(path)
	if err != nil {
		return err
	}
	f.sync(ctx, creds)

	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = ":8080"
	}
	mux := http.NewServeMux()
	mux.Handle("POST /callback", webhook.NewMultiHandler(m.Bot, webhook.WithLogger(logger)))
	served := make(chan error, 1)
	go func() { served <- m.ListenAndServe(ctx, addr, mux) }()
	for {
		select {
		case <-hup:
			creds, err := load(path)
			if err != nil {
				logger.ErrorContext(ctx, "reload bots", "err", err)
				continue
			}
			// 重载独立于退出信号，避免重载途中收到 SIGTERM 时立即中断待移除 Bot 的在途事件。
			reloadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reloadTimeout)
			f.sync(reloadCtx, creds)
			cancel()
		case err := <-served:
			return err
		}
	}
}

type credential struct {
	AppID  string `json:"app_id"`
	Secret string `json:"secret"`
}

func load(path string) ([]credential, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var creds []credential
	if err := json.Unmarshal(data, &creds); err != nil {
		return nil, err
	}
	return creds, nil
}

func newCommands() *zerino.Plugin {
	p := zerino.NewPlugin("commands")
	p.OnCommand("ping").Handle(func(c *zerino.Ctx) error {
		return c.Reply("pong")
	})
	return p
}

type fleet struct {
	m        *zerino.Manager
	opts     []zerino.Option
	commands *zerino.Plugin
	logger   *slog.Logger
	secrets  map[string]string
}

func (f *fleet) sync(ctx context.Context, creds []credential) {
	listed := make(map[string]bool, len(creds))
	for _, c := range creds {
		listed[c.AppID] = true
		if _, ok := f.m.Bot(c.AppID); ok {
			if f.secrets[c.AppID] == c.Secret {
				continue
			}
			f.remove(ctx, c.AppID)
		}
		b := zerino.New(c.AppID, c.Secret, f.opts...)
		if err := b.Install(ctx, f.commands); err != nil {
			f.logger.ErrorContext(ctx, "install plugin", "appid", c.AppID, "err", err)
			continue
		}
		if err := f.m.Register(ctx, b); err != nil {
			f.logger.ErrorContext(ctx, "register bot", "appid", c.AppID, "err", err)
			continue
		}
		f.secrets[c.AppID] = c.Secret
	}
	for appID := range f.secrets {
		if !listed[appID] {
			f.remove(ctx, appID)
		}
	}
}

func (f *fleet) remove(ctx context.Context, appID string) {
	if err := f.m.Unregister(ctx, appID); err != nil && !errors.Is(err, zerino.ErrUnknownApp) {
		f.logger.ErrorContext(ctx, "unregister bot", "appid", appID, "err", err)
	}
	if _, ok := f.m.Bot(appID); !ok {
		delete(f.secrets, appID)
	}
}
