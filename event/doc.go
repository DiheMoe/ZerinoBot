// Package event 定义 QQ 开放平台推送给机器人的事件。
//
// [Decode] 将推送信封 [Payload] 解码为带类型的事件（如 [GroupAtMessage]）。
// 推送与 OpenAPI 响应共用的平台类型（如 [JoinRequest]）统一定义在本包。
package event
