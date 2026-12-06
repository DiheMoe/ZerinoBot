// Package webhook 接收 QQ 开放平台的 Webhook 回调。
//
// [NewHandler] 返回的 http.Handler 验证请求的签名，响应开放平台配置回调地址时的验证请求，并把事件推送交给一个 [App]，通常是一个 [zerino.Bot]：
//
//	http.Handle("POST /callback", webhook.NewHandler(bot))
//
// 一个进程运行多个机器人时，用 [NewMultiHandler] 按 AppID 把回调交给 [zerino.Manager] 里的 Bot：
//
//	http.Handle("POST /callback", webhook.NewMultiHandler(m.Bot))
package webhook
