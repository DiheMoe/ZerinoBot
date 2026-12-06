package zerinotest_test

import (
	"slices"
	"testing"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/zerinotest"
)

// 用 Harness 模拟用户发消息并检查回复。
func Example() {
	testPing := func(t *testing.T) {
		h := zerinotest.New(t, func(b *zerino.Bot) {
			b.OnCommand("ping").Handle(func(c *zerino.Ctx) error { return c.Reply("pong") })
		})
		h.GroupAtMessage("group-openid", "member-openid", "ping")
		if got := h.Texts(); !slices.Equal(got, []string{"pong"}) {
			t.Fatalf("the bot sent %q, want one pong", got)
		}
	}
	_ = testPing
}

// 模拟重复推送，确认机器人只回复一次。
func ExampleHarness_Push() {
	testRepeatedPush := func(t *testing.T) {
		h := zerinotest.New(t, func(b *zerino.Bot) {
			b.OnCommand("ping").Handle(func(c *zerino.Ctx) error { return c.Reply("pong") })
		})
		ping := &event.C2CMessage{Message: event.Message{
			MsgID:   "msg-1",
			Author:  event.Author{UserOpenID: "user-openid"},
			Content: "ping",
		}}
		h.Push(ping)
		h.Push(ping)
		// 同用户消息串行处理，此条完成即表示前两条已处理完。
		h.C2CMessage("user-openid", "ping")
		if got := h.Texts(); !slices.Equal(got, []string{"pong", "pong"}) {
			t.Fatalf("the bot sent %q, want two pongs", got)
		}
	}
	_ = testRepeatedPush
}
