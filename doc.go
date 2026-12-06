// Package zerino 是 QQ 官方机器人的 Go SDK，展示名是 ZerinoBot。
//
// 用 [New] 创建一个 [Bot]，注册命令和事件的处理函数，把 Bot 交给 webhook.NewHandler 接收平台的回调，再用 [Bot.ListenAndServe] 运行它：
//
//	bot := zerino.New(appID, secret)
//	bot.OnCommand("ping").Handle(func(c *zerino.Ctx) error {
//		return c.Reply("pong")
//	})
//	mux := http.NewServeMux()
//	mux.Handle("POST /callback", webhook.NewHandler(bot))
//	err := bot.ListenAndServe(ctx, ":8080", mux) // 启动 Bot，一直运行到 ctx 结束，然后关停 Bot
//
// 一个事件被 Bot 收下之后，15 分钟内再次送来的同一个事件都会被丢弃，除非 Bot 没有处理就放弃了它，例如关停时等不及处理的排队事件。
// 所以实例在收下事件之后崩溃时，不论这个事件开始处理了没有，SDK 都不会补做，平台重推它时只要去重标记还在 Store 里也照样丢弃。
package zerino
