// Package gateway 用 WebSocket 接收 QQ 开放平台的事件推送，适合无公网地址的单实例机器人。
//
//	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
//	defer stop()
//	err := gateway.Run(ctx, bot)
//
// 需先在开放平台后台将推送方式改为 WebSocket，同一机器人只应运行一个 Run。
// 断网最晚在一个心跳周期加 10 秒后检出，期间推进旧连接的事件会丢失，强可靠场景请使用 Webhook。
// 网关会话在 Bot Store 中保留 5 分钟，期间重连且订阅类别未变时尝试 Resume 补发。
package gateway
