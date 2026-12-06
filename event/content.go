package event

import (
	"regexp"
	"strings"
)

// MessageType 是消息类型。
type MessageType int

// 消息类型常量，与平台的 message_type 字段一致。
const (
	MessageText        MessageType = 0   // 文本
	MessageArk         MessageType = 3   // 卡片，内容在 Ark 字段
	MessageParallel    MessageType = 101 // 并行消息，结构未在官方文档说明且未实测
	MessageChatHistory MessageType = 102 // 合并转发聊天记录，实测仅含平台生成的文字在 Content 里
	MessageQuote       MessageType = 103 // 引用消息，被引用内容在 Elements 里
)

// MessageScene 是消息场景信息，索引通过 [MessageScene.MsgIdx] 和 [MessageScene.RefMsgIdx] 读取。
type MessageScene struct {
	Source string   `json:"source"`
	Ext    []string `json:"ext"` // key=value 列表
}

// MsgIdx 返回 Ext 里 msg_idx 的值。
func (s MessageScene) MsgIdx() string { return s.ext("msg_idx") }

// RefMsgIdx 返回 Ext 里 ref_msg_idx 的值，非引用消息为空字符串。
func (s MessageScene) RefMsgIdx() string { return s.ext("ref_msg_idx") }

func (s MessageScene) ext(key string) string {
	for i := len(s.Ext) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(s.Ext[i], "="); ok && k == key {
			return v
		}
	}
	return ""
}

// ArkData 是卡片消息内容，不同卡片的 Fields 键不同（常见 title、desc、jump_url、preview、tag）。
type ArkData struct {
	Prompt  string         `json:"prompt"`
	ArkType string         `json:"ark_type"` // 如 tuwen（图文 H5）、miniapp（小程序）
	ArkName string         `json:"ark_name"`
	Fields  map[string]any `json:"fields"`
}

// MsgElement 是消息元素，引用消息中其 MsgIdx 等于外层的 MessageScene.RefMsgIdx()，不含被引用消息的 ID。
type MsgElement struct {
	MsgIdx      string       `json:"msg_idx"`
	MessageType MessageType  `json:"message_type"`
	Content     string       `json:"content"`
	Attachments []Attachment `json:"attachments"`
	Ark         *ArkData     `json:"ark_data"`
	Elements    []MsgElement `json:"msg_elements"`
}

// Mention 是群消息里被 @ 的用户，按官方文档定义。
// 实测 @ 机器人的 [GroupMessage] 中机器人自身的项 IsYou 和 Bot 为 true、Scope 为 single。
type Mention struct {
	ID             string     `json:"id"`
	MemberOpenID   string     `json:"member_openid"`
	Username       string     `json:"username"`
	MemberNickname string     `json:"member_nickname"`
	MemberRole     MemberRole `json:"member_role"`
	Bot            bool       `json:"bot"`
	IsYou          bool       `json:"is_you"`
	Scope          string     `json:"scope"` // all 表示 @ 全体成员，single 表示 @ 单人
}

// Tag 返回平台在消息正文中表示这次 @ 的标记，@ 全体成员为 <@all>，其余为 <@member_openid>。
func (m Mention) Tag() string {
	if m.Scope == "all" {
		return "<@all>"
	}
	return "<@" + m.MemberOpenID + ">"
}

var mentionTagPattern = regexp.MustCompile(`<@[0-9A-Za-z]+>`)

// MentionTags 按出现顺序返回 content 中形如 <@openid>（openid 只含字母和数字）和 <@all> 的 @ 标记，不核对它们是否出现在消息的 Mentions 里。
func MentionTags(content string) []string { return mentionTagPattern.FindAllString(content, -1) }

// MentionsOf 返回群消息的 Mentions 切片引用，其余事件返回 nil。
func MentionsOf(ev Event) []Mention {
	switch e := ev.(type) {
	case *GroupAtMessage:
		return e.Mentions
	case *GroupMessage:
		return e.Mentions
	}
	return nil
}
