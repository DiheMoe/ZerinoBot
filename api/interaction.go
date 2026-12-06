package api

import "context"

// InteractionCode 是回应交互时告诉平台的处理结果。
type InteractionCode int

// 交互的处理结果，取值和平台的 code 字段一致。
// 手机 QQ 不按 1 到 5 区分提示，用户看到的是“操作成功”或“请求第三方失败”，什么时候显示失败还没有确定。
const (
	InteractionOK          InteractionCode = 0 // 成功
	InteractionFailed      InteractionCode = 1 // 操作失败
	InteractionTooFrequent InteractionCode = 2 // 操作太频繁
	InteractionDuplicate   InteractionCode = 3 // 重复操作
	InteractionForbidden   InteractionCode = 4 // 没有权限
	InteractionAdminOnly   InteractionCode = 5 // 只有管理员可以操作
)

// RespondInteraction 回应一次交互，对应 PUT /interactions/{interaction_id}，interactionID 是事件里的 Interaction.InteractionID。
// 平台规定同一个 interactionID 只能回应一次，而且要在一定时间内回应。
func (c *Client) RespondInteraction(ctx context.Context, interactionID string, code InteractionCode) error {
	body := struct {
		Code InteractionCode `json:"code"`
	}{code}
	return callNoBody(ctx, c, body, "PUT /interactions/{interaction_id}", interactionID)
}
