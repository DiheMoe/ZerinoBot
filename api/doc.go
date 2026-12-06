// Package api 是 QQ 开放平台 OpenAPI 的客户端，可脱离 zerino 单独使用。
//
// [Client] 自动获取和刷新 access token，也负责 webhook 回调验签与签名，见 [Client.VerifySignature] 和 [Client.Sign]。
//
//	c := api.NewClient(appID, secret)
//	_, err := c.SendC2CMessage(ctx, userOpenID, api.MessageRequest{Message: message.Text("早上好")})
//
// 未封装的接口可通过 [Client.Do] 调用，本地参数校验失败返回满足 errors.Is(err, ErrInvalid) 的错误。
// 读响应数据的方法在响应格式异常时返回错误，发送消息的方法在平台返回 2xx 时即视为成功（[Stream.Write] 的第一个流式分片除外）。
// 群管理接口无权限时，机器人不在白名单的错误码为 40012010，非群管理员为 40011030。
package api
