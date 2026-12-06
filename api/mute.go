package api

import (
	"context"
	"fmt"
	"time"
)

// GroupMuteSetting 是群的禁言状态。
type GroupMuteSetting struct {
	Global  GlobalMuteRule    `json:"global_rule"`
	Members []MemberMuteState `json:"members"`
}

// GlobalMuteRule 是全员禁言设置（只读）。
type GlobalMuteRule struct {
	Mode           string              `json:"mode"` // none、always 或 schedule
	ScheduleRules  []MuteScheduleRule  `json:"schedule_rules"`
	RecurringRules []MuteRecurringRule `json:"recurring_rules"`
}

// MuteScheduleRule 是一条定时禁言规则。
type MuteScheduleRule struct {
	TaskID  string `json:"task_id"`
	StartAt Time   `json:"start_at"`
	EndAt   Time   `json:"end_at"`
	Enabled bool   `json:"enabled"`
}

// MuteRecurringRule 是一条每周周期禁言规则。
type MuteRecurringRule struct {
	TaskID    string `json:"task_id"`
	Weekdays  []int  `json:"weekdays"`   // 1 为周一，7 为周日（区别于 [time.Weekday]）
	StartTime string `json:"start_time"` // 北京时间 HH:mm
	EndTime   string `json:"end_time"`   // 北京时间 HH:mm，小于 StartTime 表示跨天
	Enabled   bool   `json:"enabled"`
}

// MemberMuteState 是正在被禁言的群成员。
type MemberMuteState struct {
	MemberOpenID string `json:"member_openid"`
	UnionOpenID  string `json:"union_openid"`
	Username     string `json:"username"`
	ExpireAt     Time   `json:"mute_expire_at"`
}

// GroupMuteSetting 返回群的禁言状态，对应 GET /v2/groups/{group_openid}/restrict_chat_setting，要求机器人是群管理员。
func (c *Client) GroupMuteSetting(ctx context.Context, groupOpenID string) (GroupMuteSetting, error) {
	return callJSON[GroupMuteSetting](ctx, c, nil, "GET /v2/groups/{group_openid}/restrict_chat_setting", groupOpenID)
}

// MuteOp 是成员禁言操作。
type MuteOp string

// 成员禁言操作常量。
const (
	MuteAdd    MuteOp = "add"    // 禁言
	MuteUpdate MuteOp = "update" // 修改到期时间
	MuteDelete MuteOp = "del"    // 解除禁言
)

// MemberMuteChange 是 [Client.SetGroupMemberMute] 对单个成员的禁言变更，Op 和 MemberOpenID 必填。
type MemberMuteChange struct {
	Op           MuteOp    `json:"op"`
	MemberOpenID string    `json:"member_openid"`
	ExpireAt     time.Time `json:"mute_expire_at,omitzero"` // 禁言或修改时填写，解除禁言可留零值
}

// SetGroupMemberMute 批量设置或解除群成员禁言（单次最多 20 人、最长 30 天，仅限普通成员），对应 POST /v2/groups/{group_openid}/restrict_chat_setting。
// 要求机器人是群管理员，member_openid 非法时平台会返回 HTTP 500 与错误码 50105002。
func (c *Client) SetGroupMemberMute(ctx context.Context, groupOpenID string, changes []MemberMuteChange) error {
	const route = "POST /v2/groups/{group_openid}/restrict_chat_setting"
	if len(changes) == 0 {
		return invalid(route, "members is empty")
	}
	var body struct {
		Members []MemberMuteChange `json:"members"`
	}
	for i, ch := range changes {
		if ch.Op == "" {
			return invalid(route, fmt.Sprintf("members[%d].op is empty", i))
		}
		if ch.MemberOpenID == "" {
			return invalid(route, fmt.Sprintf("members[%d].member_openid is empty", i))
		}
		ch.ExpireAt = requestTime(ch.ExpireAt)
		body.Members = append(body.Members, ch)
	}
	return callNoBody(ctx, c, body, route, groupOpenID)
}
