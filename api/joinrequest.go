package api

import (
	"context"

	"github.com/DiheMoe/ZerinoBot/event"
)

// ListJoinRequests 返回一页入群申请（默认 20，最多 50），对应 GET /v2/groups/{group_openid}/join_request_list。
// 要求机器人是群管理员，实测只返回过空列表，[event.JoinRequest] 的格式按官方文档实现，没有实测过。
func (c *Client) ListJoinRequests(ctx context.Context, groupOpenID, cursor string, limit int) (Page[event.JoinRequest], error) {
	// event.Time 宽容解码，用 Time 复验响应里的 apply_at。
	var strict struct {
		List []struct {
			ApplyAt Time `json:"apply_at"`
		} `json:"list"`
	}
	return list[event.JoinRequest](ctx, c, cursor, limit, "list", &strict, "GET /v2/groups/{group_openid}/join_request_list", groupOpenID)
}

// JoinRequestOp 是审批入群申请的操作。
type JoinRequestOp string

// 审批入群申请的操作常量。
const (
	JoinRequestApprove JoinRequestOp = "approve"
	JoinRequestDecline JoinRequestOp = "decline"
)

// JoinRequestReview 是审批入群申请的参数。
type JoinRequestReview struct {
	Op             JoinRequestOp `json:"op"`
	JoinRequestID  string        `json:"join_request_id,omitempty"`
	RejectReason   string        `json:"reject_reason,omitempty"`           // 仅拒绝时填写
	AddToBlacklist bool          `json:"add_to_member_blacklist,omitempty"` // 仅拒绝时填写
}

// ReviewJoinRequest 审批入群申请，对应 POST /v2/groups/{group_openid}/approval_join_request/{member_openid}。
// 要求机器人是群管理员，这个接口按官方文档实现，没有实测过。
func (c *Client) ReviewJoinRequest(ctx context.Context, groupOpenID, memberOpenID string, r JoinRequestReview) error {
	const route = "POST /v2/groups/{group_openid}/approval_join_request/{member_openid}"
	if r.Op == "" {
		return invalid(route, "op is empty")
	}
	return callNoBody(ctx, c, r, route, groupOpenID, memberOpenID)
}
