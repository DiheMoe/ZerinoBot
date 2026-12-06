package message

import (
	"net/url"
	"strconv"
	"strings"
)

// AtUser 返回群聊 Markdown 中 @ 指定成员的标签。
func AtUser(memberOpenID string) string {
	return `<qqbot-at-user id="` + escapeAttr(memberOpenID) + `" />`
}

// AtEveryone 返回 @ 全体成员的标签，要求机器人是群管理员（非管理员返回 40034143，管理员效果没有实测过）。
func AtEveryone() string { return "<qqbot-at-everyone />" }

// CmdEnter 返回单聊 Markdown 回车指令标签（text 限 100 字符，群聊使用返回 40034106，电脑版 QQ 点击仅填入输入框）。
func CmdEnter(text string) string {
	return `<qqbot-cmd-enter text="` + escapeAttr(text) + `" />`
}

// CmdInput 返回 Markdown 参数指令标签（text 与 show 各限 100 字符，show 为空时显示 text，reference 控制是否引用当前消息）。
func CmdInput(text, show string, reference bool) string {
	attrs := `text="` + escapeAttr(text) + `"`
	if show != "" {
		attrs += ` show="` + escapeAttr(show) + `"`
	}
	return `<qqbot-cmd-input ` + attrs + ` reference="` + strconv.FormatBool(reference) + `" />`
}

// 空格编码成 %20、加号编码成 %2B，避免解码方式差异。
func escapeAttr(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}
