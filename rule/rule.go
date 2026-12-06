package rule

import (
	"fmt"
	"slices"
	"strings"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/event"
)

// OnlyToMe 仅允许对机器人说的消息（见 [zerino.Ctx.IsToMe]）及非消息事件通过。
func OnlyToMe(c *zerino.Ctx) bool {
	if _, ok := event.MessageOf(c.Event()); ok {
		return c.IsToMe()
	}
	return true
}

// OnlyGroup 仅允许群事件通过。
func OnlyGroup(c *zerino.Ctx) bool { return c.Origin().GroupOpenID != "" }

// OnlyC2C 仅允许单聊事件通过。
func OnlyC2C(c *zerino.Ctx) bool { return c.Origin().UserOpenID != "" }

// OnlySuperUsers 仅允许 [zerino.WithSuperUsers] 指定的超级用户发出的消息与交互通过。
func OnlySuperUsers(c *zerino.Ctx) bool { return c.Bot().IsSuperUser(event.SenderOf(c.Event())) }

// OnlyUsers 仅允许 openids 中的用户发出的消息与交互通过，openids 为空或含空串时 panic。
func OnlyUsers(openids ...string) zerino.Rule {
	openids = checkOpenIDs("openid", openids)
	return func(c *zerino.Ctx) bool { return slices.Contains(openids, event.SenderOf(c.Event())) }
}

// OnlyGroups 仅允许 groupOpenIDs 中的群事件通过，groupOpenIDs 为空或含空串时 panic。
func OnlyGroups(groupOpenIDs ...string) zerino.Rule {
	groupOpenIDs = checkOpenIDs("group openid", groupOpenIDs)
	return func(c *zerino.Ctx) bool { return slices.Contains(groupOpenIDs, c.Origin().GroupOpenID) }
}

func checkOpenIDs(what string, ids []string) []string {
	if len(ids) == 0 {
		panic("rule: no " + what + " given")
	}
	if slices.Contains(ids, "") {
		panic("rule: empty " + what)
	}
	return slices.Clone(ids)
}

const (
	roleUnknown = iota
	roleMember
	roleAdmin
	roleOwner
)

func roleRank(role event.MemberRole) int {
	switch role {
	case event.RoleMember:
		return roleMember
	case event.RoleAdmin:
		return roleAdmin
	case event.RoleOwner:
		return roleOwner
	}
	return roleUnknown
}

func senderRank(c *zerino.Ctx) int {
	if m, ok := event.MessageOf(c.Event()); ok && c.Origin().GroupOpenID != "" {
		return roleRank(m.Author.MemberRole)
	}
	return roleUnknown
}

// OnlyGroupOwner 仅允许群主发出的群消息通过。
func OnlyGroupOwner(c *zerino.Ctx) bool { return senderRank(c) == roleOwner }

// OnlyGroupAdmin 仅允许群主或管理员发出的群消息通过。
func OnlyGroupAdmin(c *zerino.Ctx) bool { return senderRank(c) >= roleAdmin }

// HigherRoleThan 仅允许群角色高于 target 所指成员的发送者的群消息通过，target 为 nil 时 panic。
// 目标角色先查消息 Mentions，未命中时调用 [github.com/DiheMoe/ZerinoBot/api.Client.GroupMember]（需白名单权限），得不到已知的角色时不通过并记一条 Warn 日志，target 返回空串时不通过。
func HigherRoleThan(target func(c *zerino.Ctx) string) zerino.Rule {
	if target == nil {
		panic("rule: nil target")
	}
	return func(c *zerino.Ctx) bool {
		sender := senderRank(c)
		if sender <= roleMember {
			return false
		}
		openid := target(c)
		if openid == "" {
			return false
		}
		role, err := targetRole(c, openid)
		if err == nil && roleRank(role) == roleUnknown {
			err = fmt.Errorf("unknown role %q", role)
		}
		if err != nil {
			c.Logger().WarnContext(c, "target member role unknown", "err", err)
			return false
		}
		return sender > roleRank(role)
	}
}

func targetRole(c *zerino.Ctx, openid string) (event.MemberRole, error) {
	for _, m := range event.MentionsOf(c.Event()) {
		if m.MemberOpenID == openid && m.MemberRole != "" {
			return m.MemberRole, nil
		}
	}
	member, err := c.API().GroupMember(c, c.Origin().GroupOpenID, openid)
	return member.MemberRole, err
}

// HasImage 仅允许自身或引用元素包含图片附件的消息通过（引用图片出现在 Elements 的情况没有实测过）。
func HasImage(c *zerino.Ctx) bool {
	m, ok := event.MessageOf(c.Event())
	if !ok {
		return false
	}
	if slices.ContainsFunc(m.Attachments, isImage) {
		return true
	}
	for _, e := range m.Elements {
		if slices.ContainsFunc(e.Attachments, isImage) {
			return true
		}
	}
	return false
}

func isImage(a event.Attachment) bool { return strings.HasPrefix(a.ContentType, "image/") }

// QuotesMessage 仅允许 [event.MessageScene.RefMsgIdx] 等于 msgIdx 的消息通过，msgIdx 为空时 panic。
// 用户引用机器人消息时 RefMsgIdx 等于发送结果的 MsgIdx，这一点依据官方文档，没有实测过。
func QuotesMessage(msgIdx string) zerino.Rule {
	if msgIdx == "" {
		panic("rule: empty message index")
	}
	return func(c *zerino.Ctx) bool {
		m, ok := event.MessageOf(c.Event())
		return ok && m.MessageScene.RefMsgIdx() == msgIdx
	}
}
