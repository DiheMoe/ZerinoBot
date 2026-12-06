package api

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/DiheMoe/ZerinoBot/event"
)

// GroupInfo 是一个群的基本信息。
type GroupInfo struct {
	GroupOpenID string   `json:"group_openid"`
	Name        string   `json:"group_name"`
	FingerMemo  string   `json:"group_finger_memo"` // 群简介
	ClassText   string   `json:"group_class_text"`  // 群分类，例如“文化”
	Tags        []string `json:"group_tags"`        // 群标签
	MemberNum   int      `json:"group_member_num"`  // 群成员的人数

	UnionGroupOpenID string `json:"union_group_openid"`
}

// GroupInfo 返回一个群的基本信息，对应 GET /v2/groups/{group_openid}/info。
func (c *Client) GroupInfo(ctx context.Context, groupOpenID string) (GroupInfo, error) {
	return callJSON[GroupInfo](ctx, c, nil, "GET /v2/groups/{group_openid}/info", groupOpenID)
}

// GroupBotState 是机器人在一个群里的状态。
type GroupBotState struct {
	MemberOpenID string `json:"member_openid"` // 机器人在这个群里的 member_openid
	JoinedAt     Time   `json:"joined_at"`     // 机器人加入这个群的时间

	AllowProactiveMsg bool `json:"allow_proactive_msg"`

	// RecvMsgSetting 的取值有 all、only_mention 和 mention_and_context，含义还不清楚，也可能是空字符串。
	RecvMsgSetting string `json:"recv_msg_setting"`

	MemberRole event.MemberRole `json:"member_role"` // 机器人在群里的角色
}

// GroupBotState 返回机器人在一个群里的状态，对应 GET /v2/groups/{group_openid}/bot_state。
func (c *Client) GroupBotState(ctx context.Context, groupOpenID string) (GroupBotState, error) {
	return callJSON[GroupBotState](ctx, c, nil, "GET /v2/groups/{group_openid}/bot_state", groupOpenID)
}

// GroupMember 是一个群成员。
type GroupMember struct {
	MemberOpenID string           `json:"member_openid"`
	UnionOpenID  string           `json:"union_openid"` // 成员跨应用的统一标识，可能为空
	Username     string           `json:"username"`
	MemberRole   event.MemberRole `json:"member_role"`
	Bot          bool             `json:"bot"`
	JoinedAt     Time             `json:"joined_at"`
}

// ListGroupMembers 返回一页群成员（每页最多 30 个），对应 GET /v2/groups/{group_openid}/members。
// 要求机器人在白名单里，这个接口按官方文档实现，没有实测过。
func (c *Client) ListGroupMembers(ctx context.Context, groupOpenID, cursor string) (Page[GroupMember], error) {
	return list[GroupMember](ctx, c, cursor, 0, "members", nil, "GET /v2/groups/{group_openid}/members", groupOpenID)
}

// GroupMember 返回单个群成员信息，对应 GET /v2/groups/{group_openid}/members/{member_openid}。
// 要求机器人在白名单里，群已解散时返回错误码 40011028，这个接口按官方文档实现，没有实测过。
func (c *Client) GroupMember(ctx context.Context, groupOpenID, memberOpenID string) (GroupMember, error) {
	return callJSON[GroupMember](ctx, c, nil, "GET /v2/groups/{group_openid}/members/{member_openid}", groupOpenID, memberOpenID)
}

// RemoveGroupMembers 批量移出群成员（单次最多 20 人），对应 POST /v2/groups/{group_openid}/batch_remove_members。
// 需群主与平台管理端均开启移除权限，否则返回 40103012 或 40103011，这个接口按官方文档实现，没有实测过。
func (c *Client) RemoveGroupMembers(ctx context.Context, groupOpenID string, memberOpenIDs []string) error {
	const route = "POST /v2/groups/{group_openid}/batch_remove_members"
	if err := checkIDs(route, "member_openids", memberOpenIDs); err != nil {
		return err
	}
	body := struct {
		MemberOpenIDs []string `json:"member_openids"`
	}{memberOpenIDs}
	resp, err := callJSON[removeMembersResponse](ctx, c, body, route, groupOpenID)
	if err != nil {
		return err
	}
	if r := string(resp.Result); r != "" && r != "null" && r != `"success"` {
		return fmt.Errorf("api: %s: remove_members_result is %s", route, r)
	}
	return nil
}

type removeMembersResponse struct {
	Result json.RawMessage `json:"remove_members_result"`
}

// BlacklistUser 是群黑名单里的一个用户。
type BlacklistUser struct {
	MemberOpenID string `json:"member_openid"`
	UnionOpenID  string `json:"union_openid"`
	Username     string `json:"username"`
	Bot          bool   `json:"bot"`
	BannedAt     Time   `json:"banned_at"`
}

// ListGroupBlacklist 返回一页群黑名单（默认 20，最多 100），对应 GET /v2/groups/{group_openid}/member_blacklist。
// 要求机器人在白名单里，这个接口按官方文档实现，没有实测过。
func (c *Client) ListGroupBlacklist(ctx context.Context, groupOpenID, cursor string, limit int) (Page[BlacklistUser], error) {
	return list[BlacklistUser](ctx, c, cursor, limit, "users", nil, "GET /v2/groups/{group_openid}/member_blacklist", groupOpenID)
}

// ListOp 表示列表的增删操作。
type ListOp string

// 列表增删操作常量。
const (
	ListAdd    ListOp = "add"
	ListDelete ListOp = "del"
)

// UpdateGroupBlacklist 增删群黑名单（单次最多 20 人，仅可拉黑不在群内的用户），对应 POST /v2/groups/{group_openid}/member_blacklist，返回操作失败的 member_openid。
// 要求机器人在白名单里，这个接口按官方文档实现，没有实测过。
func (c *Client) UpdateGroupBlacklist(ctx context.Context, groupOpenID string, op ListOp, memberOpenIDs []string) ([]string, error) {
	const route = "POST /v2/groups/{group_openid}/member_blacklist"
	if op == "" {
		return nil, invalid(route, "op is empty")
	}
	if err := checkIDs(route, "member_openids", memberOpenIDs); err != nil {
		return nil, err
	}
	body := struct {
		Op            ListOp   `json:"op"`
		MemberOpenIDs []string `json:"member_openids"`
	}{op, memberOpenIDs}
	resp, err := callJSON[blacklistResponse](ctx, c, body, route, groupOpenID)
	return resp.FailOpenIDs, err
}

type blacklistResponse struct {
	FailOpenIDs []string `json:"fail_openids"`
}
