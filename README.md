# ZerinoBot

[![Go Report Card](https://goreportcard.com/badge/github.com/DiheMoe/ZerinoBot)](https://goreportcard.com/report/github.com/DiheMoe/ZerinoBot)
![ci](https://github.com/DiheMoe/ZerinoBot/workflows/ci/badge.svg)
![Badge](https://img.shields.io/badge/QQ%20Bot%20API-v2-black)
![Badge](https://img.shields.io/badge/Go-1.26+-black)
[![License](https://img.shields.io/github/license/DiheMoe/ZerinoBot.svg?style=flat-square&logo=gnu)](https://raw.githubusercontent.com/DiheMoe/ZerinoBot/main/LICENSE)



## 快速使用

```go
package main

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

func main() {
	bot := zerino.New(os.Getenv("QQ_APP_ID"), os.Getenv("QQ_APP_SECRET"),
		zerino.WithNicknames("bot"),
		zerino.WithCommandPrefixes("/"),
		zerino.WithSuperUsers("超级用户的 openid"),
	)

	bot.OnCommand("hello").
		Handle(func(c *zerino.Ctx) error {
			return c.Reply("world")
		})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Webhook
	mux := http.NewServeMux()
	mux.Handle("POST /callback", webhook.NewHandler(bot))
	err := bot.ListenAndServe(ctx, ":8080", mux)
	// WebSocket，不需要公网地址，接收方式在开放平台的后台二选一
	// err := gateway.Run(ctx, bot)
	if err != nil {
		log.Fatal(err)
	}
}
```

## 特性

- 通过 `Plugin` 实现插件式，机器人运行时也可以安装和卸载插件
- 与 QQ 开放平台的接入方式可换，目前支持 Webhook 和 WebSocket
- 通过 `Manager` 在一个进程里运行多个机器人，共用一个回调地址
- 多个实例共用 Redis 时，事件去重、多轮对话和定时任务的认领在实例之间生效
- 支持 QQ 开放平台机器人 API v2 的群聊和单聊，包括富媒体、按钮、流式消息和群管理，不支持频道
- 自带多轮对话 `flow` 和不连网络就能测试机器人的 `zerinotest`
- 核心 module 的非测试代码只依赖标准库

## 特别感谢

- [wdvxdr1123/ZeroBot](https://github.com/wdvxdr1123/ZeroBot): 基于 OneBot 协议的 Go 机器人开发框架，ZerinoBot 的名字致敬它，链式注册、`Ctx`、`On` 系列 API 和规则的写法都借鉴自它。
