package event

import "encoding/json"

// 事件类型，和信封里的 t 字段一致。
const (
	TypeGroupAtMessage    = "GROUP_AT_MESSAGE_CREATE"
	TypeGroupMessage      = "GROUP_MESSAGE_CREATE"
	TypeC2CMessage        = "C2C_MESSAGE_CREATE"
	TypeInteraction       = "INTERACTION_CREATE"
	TypeGroupAddRobot     = "GROUP_ADD_ROBOT"
	TypeGroupDelRobot     = "GROUP_DEL_ROBOT"
	TypeGroupMsgReject    = "GROUP_MSG_REJECT"
	TypeGroupMsgReceive   = "GROUP_MSG_RECEIVE"
	TypeGroupMemberAdd    = "GROUP_MEMBER_ADD"
	TypeGroupMemberRemove = "GROUP_MEMBER_REMOVE"
	TypeGroupJoinRequest  = "GROUP_JOIN_REQUEST"
	TypeFriendAdd         = "FRIEND_ADD"
	TypeFriendDel         = "FRIEND_DEL"
	TypeC2CMsgReject      = "C2C_MSG_REJECT"
	TypeC2CMsgReceive     = "C2C_MSG_RECEIVE"
)

// Event 是解码后的事件。
// [Decode] 返回的事件都是本包里的指针类型，比如 *GroupAtMessage。
type Event interface {
	Type() string
	ID() string
	setEventID(id string)
}

// Meta 是每种事件都有的信封信息。
type Meta struct {
	EventID string `json:"-"`
}

// ID 返回信封上的事件 ID。
func (m *Meta) ID() string { return m.EventID }

func (m *Meta) setEventID(id string) { m.EventID = id }

// Author 是消息的发送者，群消息填 MemberOpenID，单聊消息填 UserOpenID。
type Author struct {
	ID             string     `json:"id"`
	UserOpenID     string     `json:"user_openid"`
	MemberOpenID   string     `json:"member_openid"`
	UnionOpenID    string     `json:"union_openid"`
	Username       string     `json:"username"`
	Avatar         string     `json:"avatar"`
	MemberRole     MemberRole `json:"member_role"`
	MemberNickname string     `json:"member_nickname"`
	Bot            bool       `json:"bot"`
}

// MemberRole 是群成员角色。
type MemberRole string

// 群成员角色常量。
const (
	RoleOwner  MemberRole = "owner"  // 群主
	RoleAdmin  MemberRole = "admin"  // 管理员
	RoleMember MemberRole = "member" // 普通成员
)

// Attachment 是消息附件。
type Attachment struct {
	URL          string `json:"url"`
	Filename     string `json:"filename"`
	ContentType  string `json:"content_type"`
	Size         int64  `json:"size"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	VoiceWavURL  string `json:"voice_wav_url"`
	ASRReferText string `json:"asr_refer_text"` // 语音识别文本
}

// Message 是各类消息事件共有的字段，被动回复使用 MsgID。
type Message struct {
	MsgID        string       `json:"id"`
	Author       Author       `json:"author"`
	Content      string       `json:"content"`
	Timestamp    Time         `json:"timestamp"`
	MessageType  MessageType  `json:"message_type"`
	MessageScene MessageScene `json:"message_scene"`
	Attachments  []Attachment `json:"attachments"`
	Ark          *ArkData     `json:"ark_data"`
	Elements     []MsgElement `json:"msg_elements"`
}

// MessageOf 返回消息事件内的 [Message] 指针。
func MessageOf(ev Event) (*Message, bool) {
	switch e := ev.(type) {
	case *GroupAtMessage:
		return &e.Message, true
	case *GroupMessage:
		return &e.Message, true
	case *C2CMessage:
		return &e.Message, true
	}
	return nil, false
}

// GroupAtMessage 是群内 @ 机器人的消息，Content 已去掉 @ 机器人部分。
// 实测有全群消息权限的机器人收到 @ 消息时仅推送 [GroupMessage]，且同时 @ 其他成员时 Mentions 为空。
type GroupAtMessage struct {
	Meta
	Message
	GroupOpenID      string    `json:"group_openid"`
	UnionGroupOpenID string    `json:"union_group_openid"`
	Mentions         []Mention `json:"mentions"`
}

// Type 返回 [TypeGroupAtMessage]。
func (*GroupAtMessage) Type() string { return TypeGroupAtMessage }

// GroupMessage 是拥有全群消息权限时收到的群消息，Content 中的 @ 写成 [Mention.Tag] 返回的标记。
type GroupMessage GroupAtMessage

// Type 返回 [TypeGroupMessage]。
func (*GroupMessage) Type() string { return TypeGroupMessage }

// C2CMessage 是单聊消息。
type C2CMessage struct {
	Meta
	Message
}

// Type 返回 [TypeC2CMessage]。
func (*C2CMessage) Type() string { return TypeC2CMessage }

// InteractionKind 是交互类型。
type InteractionKind int

// 交互类型常量，其中仅按钮实测过（18/19 授权归属文档未写清未定义，实测另有 20 对应群服务设置页）。
const (
	InteractionButton       InteractionKind = 11 // 按钮点击
	InteractionQuickMenu    InteractionKind = 12 // 单聊快捷菜单
	InteractionFeedback     InteractionKind = 13 // 消息点赞或点踩
	InteractionClearSession InteractionKind = 14 // 清空会话
	InteractionStory        InteractionKind = 15 // 进出故事集
	InteractionSwitchModel  InteractionKind = 16 // 切换模型
)

// InteractionScene 是交互场景。
type InteractionScene string

// 交互场景常量。
const (
	SceneGroup InteractionScene = "group"
	SceneC2C   InteractionScene = "c2c"
)

// Interaction 是用户交互事件，被动回复使用信封事件 ID，判断场景请用 Scene（ChatType 可能缺省为 0）。
type Interaction struct {
	Meta
	InteractionID     string           `json:"id"`
	Kind              InteractionKind  `json:"type"`
	Scene             InteractionScene `json:"scene"`
	ChatType          int              `json:"chat_type"` // 1 群聊，2 单聊，可能缺省为 0
	Timestamp         Time             `json:"timestamp"`
	GroupOpenID       string           `json:"group_openid"`
	GroupMemberOpenID string           `json:"group_member_openid"`
	UserOpenID        string           `json:"user_openid"`
	Data              InteractionData  `json:"data"`
	Version           int              `json:"version"`
	ApplicationID     string           `json:"application_id"`
}

// InteractionData 是交互携带的数据，其 Type 与 Interaction.Kind 取值体系不同。
type InteractionData struct {
	Type     int                 `json:"type"`
	Resolved InteractionResolved `json:"resolved"`
}

// InteractionResolved 是平台解析后的交互数据。
// FeedbackOpt、Checked、MessageScene、Action 和 AuthorizeData 按官方文档定义，没有实测过。
type InteractionResolved struct {
	ButtonID      string        `json:"button_id"`
	ButtonData    string        `json:"button_data"`
	FeatureID     string        `json:"feature_id"`
	MsgID         string        `json:"message_id"`
	FeedbackOpt   string        `json:"feedback_opt"` // LIKE 或 UNLIKE
	Checked       int           `json:"checked"`
	Action        string        `json:"action"` // ENTER_STORY 或 QUIT_STORY
	MessageScene  MessageScene  `json:"message_scene"`
	AuthorizeData AuthorizeData `json:"authorize_data"`
}

// AuthorizeData 是授权信息，按官方文档定义，没有实测过。
type AuthorizeData struct {
	OptScene string `json:"opt_scene"` // setting 或 dialog
	Scope    string `json:"scope"`     // c2c_push 或 group_push
}

// Type 返回 [TypeInteraction]。
func (*Interaction) Type() string { return TypeInteraction }

// NeedsResponse 报告交互是否需要回应（仅按钮与快捷菜单需要）。
func (e *Interaction) NeedsResponse() bool {
	return e.Kind == InteractionButton || e.Kind == InteractionQuickMenu
}

// GroupNotice 是群相关的通知事件共有的字段。
type GroupNotice struct {
	Meta
	GroupOpenID    string `json:"group_openid"`
	OpMemberOpenID string `json:"op_member_openid"` // 执行这个操作的群成员
	Timestamp      Time   `json:"timestamp"`
}

// GroupAddRobot 是机器人被拉进群时收到的事件。
type GroupAddRobot struct {
	GroupNotice
	UnionGroupOpenID string `json:"union_group_openid"`
}

// Type 返回 [TypeGroupAddRobot]。
func (*GroupAddRobot) Type() string { return TypeGroupAddRobot }

// GroupDelRobot 是机器人被移出群时收到的事件。
type GroupDelRobot struct {
	GroupNotice
	UnionGroupOpenID string `json:"union_group_openid"`
}

// Type 返回 [TypeGroupDelRobot]。
func (*GroupDelRobot) Type() string { return TypeGroupDelRobot }

// GroupMsgReject 是群管理员关闭机器人的主动消息时收到的事件。
type GroupMsgReject struct{ GroupNotice }

// Type 返回 [TypeGroupMsgReject]。
func (*GroupMsgReject) Type() string { return TypeGroupMsgReject }

// GroupMsgReceive 是群管理员开启机器人的主动消息时收到的事件。
type GroupMsgReceive struct{ GroupNotice }

// Type 返回 [TypeGroupMsgReceive]。
func (*GroupMsgReceive) Type() string { return TypeGroupMsgReceive }

// UserNotice 是单聊用户相关的通知事件共有的字段。
type UserNotice struct {
	Meta
	UserOpenID string `json:"openid"` // 用户的 user_openid
	Timestamp  Time   `json:"timestamp"`
}

// FriendAuthor 是添加或删除机器人好友的用户。
type FriendAuthor struct {
	UnionOpenID string `json:"union_openid"` // 官方文档说这是用户跨应用的统一 openid
}

// FriendAdd 是用户添加机器人为好友的事件，通过分享链接添加时 Scene 为 2003、SceneParam 为 callbackData。
type FriendAdd struct {
	UserNotice
	Author     FriendAuthor `json:"author"`
	Scene      int          `json:"scene"`
	SceneParam string       `json:"scene_param"`
	ShortCode  string       `json:"short_code"`
}

// Type 返回 [TypeFriendAdd]。
func (*FriendAdd) Type() string { return TypeFriendAdd }

// FriendDel 是用户删除机器人好友的事件。
type FriendDel struct {
	UserNotice
	Author FriendAuthor `json:"author"`
}

// Type 返回 [TypeFriendDel]。
func (*FriendDel) Type() string { return TypeFriendDel }

// C2CMsgReject 是用户关闭单聊主动消息的事件。
type C2CMsgReject struct{ UserNotice }

// Type 返回 [TypeC2CMsgReject]。
func (*C2CMsgReject) Type() string { return TypeC2CMsgReject }

// C2CMsgReceive 是用户开启单聊主动消息的事件。
type C2CMsgReceive struct{ UserNotice }

// Type 返回 [TypeC2CMsgReceive]。
func (*C2CMsgReceive) Type() string { return TypeC2CMsgReceive }

// Unknown 表示本包未识别的事件。
type Unknown struct {
	Meta
	EventType string
	Raw       json.RawMessage
}

// Type 返回信封里的事件类型。
func (e *Unknown) Type() string { return e.EventType }

// MarshalJSON 原样输出 Raw。
func (e Unknown) MarshalJSON() ([]byte, error) {
	if len(e.Raw) == 0 {
		return []byte("null"), nil
	}
	return e.Raw, nil
}
