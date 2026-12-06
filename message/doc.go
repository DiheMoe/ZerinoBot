// Package message 构造机器人要发送的消息。
//
// 常用的消息用本包的构造函数创建，例如 [Text]、[Markdown]、[Image]、[Card]。
// 正文里的 @ 和指令是一段特定格式的文字，用 [AtUser]、[CmdInput] 等函数生成，再拼进正文。
// 这些函数自己把参数按 URL 编码写进标签，所以参数要传没有编码的原文。
package message
