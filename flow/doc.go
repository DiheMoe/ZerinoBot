// Package flow 实现基于 Bot Store 的多轮对话，支持多实例共享 Store 接续。
//
//	flows := flow.NewEngine()
//	bot.OnCommand("注册").Handle(flow.StartHandler(flows, register))
//	if err := bot.Install(ctx, flows.Plugin()); err != nil {
//		log.Fatal(err)
//	}
//
// 多实例部署时各节点时钟须基本一致，实例在步骤途中崩溃后，租约过期时用户下条消息会重跑该步骤。
package flow
