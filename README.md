# ZerinoBot

[![Go Reference](https://pkg.go.dev/badge/github.com/DiheMoe/ZerinoBot.svg)](https://pkg.go.dev/github.com/DiheMoe/ZerinoBot)
[![Go Report Card](https://goreportcard.com/badge/github.com/DiheMoe/ZerinoBot)](https://goreportcard.com/report/github.com/DiheMoe/ZerinoBot)
![ci](https://github.com/DiheMoe/ZerinoBot/workflows/ci/badge.svg)
![Badge](https://img.shields.io/badge/QQ%20Bot%20API-v2-black)
![Badge](https://img.shields.io/badge/Go-1.26+-black)
[![License](https://img.shields.io/github/license/DiheMoe/ZerinoBot.svg?style=flat-square&logo=gnu)](https://raw.githubusercontent.com/DiheMoe/ZerinoBot/master/LICENSE)

## 快速使用

```bash
go get github.com/DiheMoe/ZerinoBot
```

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

- 通过 `Plugin` 实现插件式，支持在机器人运行时热安装、热卸载插件，并附带启停钩子、后台任务与 HTTP 路径
- 链式路由注册、类型安全的泛型事件匹配 `On[E]`、内置规则 `rule` 与命令行风格参数解析 `ParseArgs`
- 与 QQ 开放平台的接入方式可换，目前支持 Webhook（`webhook`）和 WebSocket（`gateway`）
- 通过 `Manager` 在一个进程里运行多个机器人，共用一个回调地址
- 多个实例共用 Redis（独立子模块 `redisstore`）时，事件去重、多轮对话和定时任务的认领在实例之间生效
- 支持 QQ 开放平台机器人 API v2 的群聊和单聊，包括富媒体（含大文件分片上传）、按钮、流式消息和群管理，不支持频道
- 自带多轮对话 `flow` 和不连网络就能端到端测试机器人的 `zerinotest`
- 核心 module 的非测试代码只依赖标准库

## 文档与示例

完整 API 文档见 [pkg.go.dev](https://pkg.go.dev/github.com/DiheMoe/ZerinoBot)。[examples](examples) 下提供了可直接运行的示例：

| 示例 | 说明 |
| --- | --- |
| [echo](examples/echo) | 基础命令、生命周期钩子与优雅关停 |
| [websocket](examples/websocket) | 通过 WebSocket 网关接收事件 |
| [plugin](examples/plugin) | 插件路由、跨实例定时任务认领（`ClaimOnce`）与插件 HTTP 接口 |
| [buttons](examples/buttons) | Markdown 按钮与交互回调处理 |
| [flow](examples/flow) | 多轮对话（单机内存 / Redis 多实例接续） |
| [multitenant](examples/multitenant) | 单进程托管多机器人与 `SIGHUP` 热重载凭证 |
| [recipes](examples/recipes) | 限流、冷却、媒体缓存、回复窗口降级与流式消息节流 |
| [otel](examples/otel) | 使用 OpenTelemetry 追踪事件处理与 OpenAPI 调用 |

需要多实例共享状态时，单独引入 Redis 存储适配器：

```bash
go get github.com/DiheMoe/ZerinoBot/redisstore
```

## 特别感谢

- [wdvxdr1123/ZeroBot](https://github.com/wdvxdr1123/ZeroBot): 基于 OneBot 协议的 Go 机器人开发框架，ZerinoBot 的名字致敬它，链式注册、`Ctx`、`On` 系列 API 和规则的写法都借鉴自它。
