package rule_test

import (
	"net/http"
	"testing"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/rule"
	"github.com/DiheMoe/ZerinoBot/zerinotest"
)

func TestHigherRoleThan(t *testing.T) {
	const memberPath = "/v2/groups/g1/members/M2"
	tests := []struct {
		name     string
		sender   event.MemberRole
		mention  event.MemberRole // 消息里 @ 的目标成员 M2 的角色，为空时消息没有 @ M2
		status   int              // 群成员接口的状态码，为 0 时测试不设置这个接口的响应
		body     string           // 群成员接口的响应体
		want     bool
		apiCalls int
	}{
		{"admin over a mentioned member", "admin", "member", 0, "", true, 0},
		{"admin over a mentioned admin", "admin", "admin", 0, "", false, 0},
		{"owner over an admin from the API", "owner", "", http.StatusOK, `{"member_openid":"M2","member_role":"admin"}`, true, 1},
		{"unknown role from the API", "owner", "", http.StatusOK, `{"member_openid":"M2","member_role":"boss"}`, false, 1},
		{"API error", "admin", "", http.StatusBadRequest, `{"code":11253,"err_code":40012010,"message":"应用无接口访问权限"}`, false, 1},
	}
	higher := rule.HigherRoleThan(func(*zerino.Ctx) string { return "M2" })
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := &event.GroupMessage{
				Message:     event.Message{MsgID: "msg-1", Author: event.Author{MemberOpenID: "m1", MemberRole: tt.sender}, Content: "ping"},
				GroupOpenID: "g1",
			}
			if tt.mention != "" {
				ev.Content = "禁言 <@M2>"
				ev.Mentions = []event.Mention{{ID: "M2", MemberOpenID: "M2", MemberRole: tt.mention, Scope: "single"}}
			}
			var passed bool
			h := zerinotest.New(t, func(b *zerino.Bot) {
				b.Use(func(next zerino.Handler) zerino.Handler {
					return func(c *zerino.Ctx) error {
						passed = higher(c)
						return next(c)
					}
				})
			})
			if tt.status != 0 {
				h.Stub(http.MethodGet, memberPath, tt.status, tt.body)
			}
			h.PushAndWait(ev)
			if passed != tt.want {
				t.Errorf("rule returned %v, want %v", passed, tt.want)
			}
			if got := len(h.Requests()); got != tt.apiCalls {
				t.Errorf("made %d API calls, want %d", got, tt.apiCalls)
			}
		})
	}
}
