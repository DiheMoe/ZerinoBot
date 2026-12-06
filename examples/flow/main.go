// flow 演示多轮注册对话，配置 REDIS_ADDR 时支持多实例接续。
// 环境变量：QQ_APP_ID、QQ_APP_SECRET、可选 QQ_SANDBOX=1（仅单聊）、ADDR（默认 :8080）与 REDIS_ADDR。
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/flow"
	"github.com/DiheMoe/ZerinoBot/redisstore"
	"github.com/DiheMoe/ZerinoBot/store"
	"github.com/DiheMoe/ZerinoBot/webhook"
)

type profile struct {
	Name string
	Age  int
}

func newRegister() *flow.Flow[profile] {
	return flow.New[profile]("register", flow.WithIdleTimeout(2*time.Minute), flow.WithCancelOn("取消")).
		Step(func(c *zerino.Ctx, _ *profile) (flow.Action, error) {
			return flow.Next, c.Reply("你叫什么？")
		}).
		Step(func(c *zerino.Ctx, p *profile) (flow.Action, error) {
			name := c.Text()
			if strings.Contains(name, "<qqbot-") {
				return flow.Retry, c.Reply("名字里不能有平台的标签，请换一个")
			}
			p.Name = name
			return flow.Next, c.Reply("几岁？")
		}).
		Step(func(c *zerino.Ctx, p *profile) (flow.Action, error) {
			age, err := strconv.Atoi(c.Text())
			if err != nil || age <= 0 {
				return flow.Retry, c.Reply("请输入一个正整数")
			}
			p.Age = age
			return flow.End, c.Reply(fmt.Sprintf("%s，%d 岁，注册成功", p.Name, p.Age))
		}).
		OnExit(func(c *zerino.Ctx, _ *profile, r flow.ExitReason) error {
			switch r {
			case flow.ExitCanceled:
				return c.Reply("已取消注册")
			case flow.ExitIdleTimeout:
				return c.Reply("上一次注册已经超时，请重新发送“注册”")
			case flow.ExitTooManyRetries:
				return c.Reply("输入错误的次数太多，请重新发送“注册”")
			}
			return nil
		})
}

func onError(c *zerino.Ctx, err error) {
	if errors.Is(err, flow.ErrBusy) {
		replyErr := c.Reply("上一步还在处理，请稍后再发")
		if replyErr == nil {
			return
		}
		err = errors.Join(err, replyErr)
	}
	c.Logger().ErrorContext(c, "handle event", "err", err)
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	s := store.NewMemory()
	if addr := os.Getenv("REDIS_ADDR"); addr != "" {
		rdb := redis.NewClient(&redis.Options{Addr: addr})
		defer rdb.Close()
		s = redisstore.New(rdb)
	}
	opts := []zerino.Option{zerino.WithLogger(logger), zerino.WithStore(s), zerino.WithOnError(onError)}
	if os.Getenv("QQ_SANDBOX") == "1" {
		opts = append(opts, zerino.WithBaseURL(api.SandboxBaseURL))
	}
	bot := zerino.New(os.Getenv("QQ_APP_ID"), os.Getenv("QQ_APP_SECRET"), opts...)
	flows := flow.NewEngine()
	bot.OnCommand("注册").Handle(flow.StartHandler(flows, newRegister()))
	if err := bot.Install(ctx, flows.Plugin()); err != nil {
		logger.ErrorContext(ctx, "install flow plugin", "err", err)
		os.Exit(1)
	}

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
