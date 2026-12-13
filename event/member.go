package event

// GroupMemberAdd 是群成员加入事件，实测可用信封事件 ID 被动回复。
type GroupMemberAdd struct {
	Meta
	GroupOpenID      string `json:"group_openid"`
	UnionGroupOpenID string `json:"union_group_openid"`
	MemberOpenID     string `json:"member_openid"`
	UnionOpenID      string `json:"union_openid"` // 成员跨应用的统一 openid
	Timestamp        Time   `json:"timestamp"`
}

// Type 返回 [TypeGroupMemberAdd]。
func (*GroupMemberAdd) Type() string { return TypeGroupMemberAdd }

// GroupMemberRemove 是群成员退群或被移出事件。
type GroupMemberRemove struct {
	Meta
	GroupOpenID      string `json:"group_openid"`
	UnionGroupOpenID string `json:"union_group_openid"`
	MemberOpenID     string `json:"member_openid"`
	UnionOpenID      string `json:"union_openid"` // 成员跨应用的统一 openid
	UserOpenID       string `json:"user_openid"`  // 可能为空
	Timestamp        Time   `json:"timestamp"`
}

// Type 返回 [TypeGroupMemberRemove]。
func (*GroupMemberRemove) Type() string { return TypeGroupMemberRemove }

// GroupJoinRequest 是入群申请事件（仅机器人为群管理员时推送），这个事件按官方文档实现，没有实测过。
type GroupJoinRequest struct {
	Meta
	JoinRequest
	GroupOpenID  string        `json:"group_openid"`
	AutoApproved *AutoApproved `json:"auto_approved"` // 仅自动审批通过时有值
}

// Type 返回 [TypeGroupJoinRequest]。
func (*GroupJoinRequest) Type() string { return TypeGroupJoinRequest }

// JoinRequest 是入群申请数据，用于 [GroupJoinRequest] 与 [github.com/DiheMoe/ZerinoBot/api.Client.ListJoinRequests]。
type JoinRequest struct {
	JoinRequestID string     `json:"join_request_id"`
	MemberOpenID  string     `json:"member_openid"`
	UnionOpenID   string     `json:"union_openid"`
	Username      string     `json:"username"`
	Bot           bool       `json:"bot"`
	ApplyAt       Time       `json:"apply_at"`
	ApplySource   string     `json:"apply_source"` // self_apply 或 invited
	InvitedBy     string     `json:"invited_by"`   // 仅 ApplySource 为 invited 时有值
	RiskTips      string     `json:"risk_tips"`
	VerifyInfo    VerifyInfo `json:"verify_info"`
}

// VerifyInfo 是入群验证方式及申请人填写的内容。
type VerifyInfo struct {
	Method        string     `json:"method"` // verify_message 或 admin_review_qa
	VerifyMessage string     `json:"verify_message"`
	ReviewQAList  []ReviewQA `json:"review_qa_list"`
}

// ReviewQA 是管理员设置的一个入群问题，以及申请人的回答。
type ReviewQA struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

// AutoApproved 说明入群申请被哪个入群自动审批策略通过了。
type AutoApproved struct {
	StrategyID string `json:"strategy_id"`
}
