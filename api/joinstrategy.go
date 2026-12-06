package api

import (
	"context"
	"time"
)

// JoinStrategyState 表示入群自动审批策略是否启用。
type JoinStrategyState string

// 策略是否启用，取值和平台的 is_enable 字段一致。
const (
	JoinStrategyOn  JoinStrategyState = "on"
	JoinStrategyOff JoinStrategyState = "off"
)

// JoinStrategy 是机器人级别的入群自动审批策略，关联若干群和 QQ 号白名单。
type JoinStrategy struct {
	ID                 string            `json:"strategy_id"`
	GroupOpenIDs       []string          `json:"group_openids"`
	GroupIDs           []string          `json:"group_ids"` // 响应中为脱敏群号字符串，例如 10****499
	WhitelistUserCount int               `json:"whitelist_user_count"`
	State              JoinStrategyState `json:"is_enable"`
	ExpireAt           Time              `json:"expire_at"`
	CreatedAt          Time              `json:"created_at"`
	UpdatedAt          Time              `json:"updated_at"`
	Remark             string            `json:"remark"`
}

// ListJoinStrategies 返回一页入群自动审批策略（默认 20，最多 50），对应 GET /v2/groups/join_approval_strategy。
func (c *Client) ListJoinStrategies(ctx context.Context, cursor string, limit int) (Page[JoinStrategy], error) {
	return list[JoinStrategy](ctx, c, cursor, limit, "strategies", nil, "GET /v2/groups/join_approval_strategy")
}

// JoinStrategyCreate 是创建入群自动审批策略的参数，GroupOpenIDs 与 GroupIDs 须恰好设置其一（最多 100 个群）。
type JoinStrategyCreate struct {
	GroupOpenIDs []string          `json:"group_openids,omitempty"`
	GroupIDs     []uint64          `json:"group_ids,omitempty"`
	State        JoinStrategyState `json:"is_enable,omitempty"` // 默认启用
	ExpireAt     time.Time         `json:"expire_at,omitzero"`  // 零值默认一年后过期
	Remark       string            `json:"remark,omitempty"`    // 最多 255 字
}

// CreateJoinStrategy 创建入群自动审批策略（单机器人最多 20 个，需在群内为管理员才生效），对应 POST /v2/groups/join_approval_strategy。
// 返回的策略仅含 ID、State 和 ExpireAt，失败重试前请先用 [Client.ListJoinStrategies] 确认是否已创建。
func (c *Client) CreateJoinStrategy(ctx context.Context, req JoinStrategyCreate) (JoinStrategy, error) {
	const route = "POST /v2/groups/join_approval_strategy"
	if err := checkGroups(route, "group_openids", req.GroupOpenIDs, req.GroupIDs); err != nil {
		return JoinStrategy{}, err
	}
	req.ExpireAt = requestTime(req.ExpireAt)
	return callJSON[JoinStrategy](ctx, c, req, route)
}

func checkGroups(route, key string, openIDs []string, ids []uint64) error {
	if (len(openIDs) == 0) == (len(ids) == 0) {
		return invalid(route, "exactly one of group_openids and group_ids must be set")
	}
	if len(openIDs) != 0 {
		return checkIDs(route, key, openIDs)
	}
	return nil
}

// JoinStrategyGroupChange 增删策略关联的群，GroupOpenIDs 与 GroupIDs 须恰好设置其一并与创建时一致。
type JoinStrategyGroupChange struct {
	Op           ListOp   `json:"op"`
	GroupOpenIDs []string `json:"group_openids,omitempty"`
	GroupIDs     []uint64 `json:"group_ids,omitempty"`
}

// JoinStrategyUpdate 修改入群自动审批策略，零值字段保持不变，全为零值返回满足 errors.Is(err, ErrInvalid) 的错误。
type JoinStrategyUpdate struct {
	State    JoinStrategyState        `json:"is_enable,omitempty"`
	ExpireAt time.Time                `json:"expire_at,omitzero"`
	Groups   *JoinStrategyGroupChange `json:"group_action,omitempty"`
	Remark   string                   `json:"remark,omitempty"`
}

// UpdateJoinStrategy 修改入群自动审批策略，对应 PATCH /v2/groups/join_approval_strategy/{strategy_id}，返回仅含 ID、State 和 ExpireAt 的策略。
// 这个接口按官方文档实现，没有实测过。
func (c *Client) UpdateJoinStrategy(ctx context.Context, strategyID string, req JoinStrategyUpdate) (JoinStrategy, error) {
	const route = "PATCH /v2/groups/join_approval_strategy/{strategy_id}"
	req.ExpireAt = requestTime(req.ExpireAt)
	if req.State == "" && req.ExpireAt.IsZero() && req.Groups == nil && req.Remark == "" {
		return JoinStrategy{}, invalid(route, "no field to update")
	}
	if g := req.Groups; g != nil {
		if g.Op == "" {
			return JoinStrategy{}, invalid(route, "group_action.op is empty")
		}
		if err := checkGroups(route, "group_action.group_openids", g.GroupOpenIDs, g.GroupIDs); err != nil {
			return JoinStrategy{}, err
		}
	}
	s, err := callJSON[JoinStrategy](ctx, c, req, route, strategyID)
	if err != nil {
		return JoinStrategy{}, err
	}
	s.ID = strategyID
	return s, nil
}

// DeleteJoinStrategy 删除入群自动审批策略，对应 DELETE /v2/groups/join_approval_strategy/{strategy_id}。
func (c *Client) DeleteJoinStrategy(ctx context.Context, strategyID string) error {
	return callNoBody(ctx, c, nil, "DELETE /v2/groups/join_approval_strategy/{strategy_id}", strategyID)
}

// ExecuteJoinStrategy 触发平台异步审批策略关联群的待审入群申请（约 10 分钟完成），对应 POST /v2/groups/join_approval_strategy/{strategy_id}/execute。
// 这个接口按官方文档实现，没有实测过。
func (c *Client) ExecuteJoinStrategy(ctx context.Context, strategyID string) error {
	return callNoBody(ctx, c, struct{}{}, "POST /v2/groups/join_approval_strategy/{strategy_id}/execute", strategyID)
}

// UpdateJoinStrategyWhitelist 增删策略白名单中的 QQ 号（单次最多 1 万，总量最多 10 万），对应 POST /v2/groups/join_approval_strategy/{strategy_id}/whitelist_users。
// 这个接口按官方文档实现，没有实测过。
func (c *Client) UpdateJoinStrategyWhitelist(ctx context.Context, strategyID string, op ListOp, qqNumbers []string) (JoinStrategy, error) {
	const route = "POST /v2/groups/join_approval_strategy/{strategy_id}/whitelist_users"
	if op == "" {
		return JoinStrategy{}, invalid(route, "op is empty")
	}
	if err := checkIDs(route, "whitelist_users", qqNumbers); err != nil {
		return JoinStrategy{}, err
	}
	body := struct {
		Op             ListOp   `json:"op"`
		WhitelistUsers []string `json:"whitelist_users"`
	}{op, qqNumbers}
	s, err := callJSON[JoinStrategy](ctx, c, body, route, strategyID)
	if err != nil {
		return JoinStrategy{}, err
	}
	s.ID = strategyID
	return s, nil
}
