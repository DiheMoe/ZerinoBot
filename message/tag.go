package message

import (
	"net/url"
	"regexp"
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

// EscapeTags 让 text 中的平台标签失效后返回，用于发出用户或模型写的文字，例如复读时防止 <qqbot-at-everyone /> 真的 @ 全体成员。
// 以 <qqbot- 或 <@ 开头的标签，开头的 < 换成全角的 ＜，不区分大小写，其余文字不变。
// 平台是否区分标签的大小写、文字消息里的标签是否生效、发出的消息里 <@openid> 能否 @ 到人都没有实测过，这里一律按会生效处理。
func EscapeTags(text string) string {
	return tagStart.ReplaceAllString(text, "＜$1")
}

var tagStart = regexp.MustCompile(`<(@|(?i:qqbot-))`)

// 空格编码成 %20、加号编码成 %2B，避免解码方式差异。
func escapeAttr(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}
