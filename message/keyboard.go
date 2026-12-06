package message

import "encoding/json"

// Keyboard 是 Markdown 消息下方的按钮键盘，TemplateID 与非空 Rows 须恰好设置其一。
type Keyboard struct {
	TemplateID string
	Rows       []Row
}

// MarshalJSON 按平台的格式编码键盘。
func (k *Keyboard) MarshalJSON() ([]byte, error) {
	if k.TemplateID != "" {
		return json.Marshal(struct {
			ID string `json:"id"`
		}{k.TemplateID})
	}
	type content struct {
		Rows []Row `json:"rows"`
	}
	return json.Marshal(struct {
		Content content `json:"content"`
	}{content{k.Rows}})
}

// Row 是键盘里的一行按钮，按钮从左到右排列。
type Row struct {
	Buttons []Button `json:"buttons"`
}

// Button 是键盘上的一个按钮。
type Button struct {
	ID         string     `json:"id,omitempty"` // 同一个键盘里不能重复
	RenderData RenderData `json:"render_data"`
	Action     Action     `json:"action"`

	// GroupID 相同的按钮是一组，同一组里有一个按钮被点击后，其他按钮会变灰。
	// GroupID 只对回调按钮有效。
	GroupID string `json:"group_id,omitempty"`
}

// CallbackButton 返回一个所有人都能点击的回调按钮，点击前后按钮上的文字都是 label。
// 用户点击按钮时，平台推送一个交互事件，事件的 ButtonData 是 data。
func CallbackButton(label, data string) Button {
	return Button{
		RenderData: RenderData{Label: label, VisitedLabel: label},
		Action: Action{
			Type:       ActionCallback,
			Permission: Permission{Type: PermissionEveryone},
			Data:       data,
		},
	}
}

// RenderData 决定按钮的外观。
type RenderData struct {
	Label        string      `json:"label"` // 最多 10 个字
	VisitedLabel string      `json:"visited_label,omitempty"`
	Style        ButtonStyle `json:"style"`
}

// ButtonStyle 是按钮的样式。
type ButtonStyle int

// 按钮样式，取值和平台的 style 字段一致。
const (
	StyleGrayBorder ButtonStyle = 0 // 灰色线框
	StyleBlueBorder ButtonStyle = 1 // 蓝色线框
	StyleRedText    ButtonStyle = 3 // 白色背景，红色文字
	StyleBlueFilled ButtonStyle = 4 // 蓝色背景，白色文字
)

// Action 决定点击按钮后的行为，Reference 和 UnsupportTips 按官方文档实现，没有实测过。
type Action struct {
	Type          ActionType `json:"type"`
	Permission    Permission `json:"permission"`
	Data          string     `json:"data"`
	Enter         bool       `json:"enter,omitempty"`  // 指令按钮直接发送（文档称仅单聊有效）
	Reference     bool       `json:"reply,omitempty"`  // 指令按钮引用当前消息
	Anchor        Anchor     `json:"anchor,omitempty"` // 为 [AnchorImagePicker] 时打开选图器并覆盖 Enter（文档称仅手机 QQ 单聊有效）
	Modal         *Modal     `json:"modal,omitempty"`
	UnsupportTips string     `json:"unsupport_tips,omitempty"`
}

// Anchor 指定点击指令按钮时打开的客户端组件。
type Anchor int

// AnchorImagePicker 表示打开选图器。
const AnchorImagePicker Anchor = 1

// Modal 是点击按钮后的确认弹窗（Content 限 40 字且无链接，ConfirmText/CancelText 限 4 字）。
// 电脑版 QQ 上回调按钮直接触发交互而不弹窗。
type Modal struct {
	Content     string `json:"content"`
	ConfirmText string `json:"confirm_text,omitempty"`
	CancelText  string `json:"cancel_text,omitempty"`
}

// ActionType 是按钮行为类型。
type ActionType int

// 按钮行为常量。
const (
	ActionJump     ActionType = 0 // 打开链接
	ActionCallback ActionType = 1 // 触发交互事件
	ActionCommand  ActionType = 2 // 填入输入框
)

// Permission 决定可点击按钮的用户范围，零值表示仅 UserIDs（为空即无人可点）。
type Permission struct {
	Type    PermissionType `json:"type"`
	UserIDs []string       `json:"specify_user_ids,omitempty"`
}

// PermissionType 是按钮的点击权限。
type PermissionType int

// 点击权限，取值和平台的 permission.type 字段一致。
const (
	PermissionUsers    PermissionType = 0 // 只有 UserIDs 里的用户可以点击
	PermissionManagers PermissionType = 1 // 只有管理员可以点击
	PermissionEveryone PermissionType = 2 // 所有人都可以点击
)
