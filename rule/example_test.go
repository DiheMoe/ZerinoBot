package rule_test

import (
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/rule"
)

// 群主和管理员用“禁言 @成员”禁言角色更低的成员（需机器人具备接收群全部消息的权限）。
func ExampleHigherRoleThan() {
	mentioned := func(c *zerino.Ctx) string {
		if members := c.MentionedMembers(); len(members) > 0 {
			return members[0].MemberOpenID
		}
		return ""
	}
	bot := zerino.New("app-id", "app-secret")
	bot.OnCommand("禁言").Rules(rule.HigherRoleThan(mentioned)).Handle(func(c *zerino.Ctx) error {
		mute := api.MemberMuteChange{
			Op:           api.MuteAdd,
			MemberOpenID: mentioned(c),
			ExpireAt:     time.Now().Add(10 * time.Minute),
		}
		return c.API().SetGroupMemberMute(c, c.Origin().GroupOpenID, []api.MemberMuteChange{mute})
	})
}
