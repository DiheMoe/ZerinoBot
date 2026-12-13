package zerino

import (
	"strings"
	"testing"

	"github.com/DiheMoe/ZerinoBot/event"
)

func TestEventKinds(t *testing.T) {
	const randomSession = "e:<random>"
	meta := func(id string) event.Meta { return event.Meta{EventID: id} }
	notice := func(id string) event.GroupNotice {
		return event.GroupNotice{Meta: meta(id), GroupOpenID: "g1", OpMemberOpenID: "m1"}
	}
	user := func(id string) event.UserNotice { return event.UserNotice{Meta: meta(id), UserOpenID: "u1"} }
	tests := []struct {
		name    string
		ev      event.Event
		session string
		ref     passiveRef // 零值表示不能被动回复
		dedup   string
	}{
		{
			name: "group at message",
			ev: &event.GroupAtMessage{
				Meta:        meta("e1"),
				Message:     event.Message{MsgID: "msg-1", Author: event.Author{MemberOpenID: "m1"}},
				GroupOpenID: "g1",
			},
			session: "g:g1:m1",
			ref:     passiveRef{msgID: "msg-1"},
			dedup:   "msg-1",
		},
		{
			name:    "group message",
			ev:      &event.GroupMessage{Meta: meta("e2"), Message: event.Message{MsgID: "msg-1", Author: event.Author{MemberOpenID: "m1"}}, GroupOpenID: "g1"},
			session: "g:g1:m1",
			ref:     passiveRef{msgID: "msg-1"},
			dedup:   "msg-1",
		},
		{"c2c message", &event.C2CMessage{Meta: meta("e3"), Message: event.Message{MsgID: "msg-1", Author: event.Author{UserOpenID: "u1"}}},
			"u:u1", passiveRef{msgID: "msg-1"}, "msg-1"},
		{
			name:    "group button",
			ev:      &event.Interaction{Meta: meta("e4"), Kind: event.InteractionButton, Scene: event.SceneGroup, GroupOpenID: "g1", GroupMemberOpenID: "m1"},
			session: "g:g1:m1",
			ref:     passiveRef{eventID: "e4"},
			dedup:   "e4",
		},
		{
			// 实测群服务设置交互不带 group_member_openid，见 event/testdata/interaction_type20.json。
			name:    "group robot settings interaction",
			ev:      &event.Interaction{Meta: meta("e28"), Kind: 20, Scene: event.SceneGroup, GroupOpenID: "g1"},
			session: "g:g1",
			ref:     passiveRef{},
			dedup:   "e28",
		},
		{"group add robot", &event.GroupAddRobot{GroupNotice: notice("e8")},
			"g:g1", passiveRef{eventID: "e8"}, "e8"},
		{"group member add", &event.GroupMemberAdd{Meta: meta("e12"), GroupOpenID: "g1", MemberOpenID: "m1"},
			"g:g1:m1", passiveRef{eventID: "e12"}, "e12"},
		{"group member remove", &event.GroupMemberRemove{Meta: meta("e13"), GroupOpenID: "g1", MemberOpenID: "m1"},
			"g:g1:m1", passiveRef{}, "e13"},
		{"unknown", &event.Unknown{Meta: meta("e19"), EventType: "SOMETHING_NEW"},
			"e:e19", passiveRef{}, "e19"},

		{"unknown without id", &event.Unknown{EventType: "SOMETHING_NEW"},
			randomSession, passiveRef{}, ""},

		{
			name:    "group message without msg id",
			ev:      &event.GroupMessage{Meta: meta("e30"), Message: event.Message{Author: event.Author{MemberOpenID: "m1"}}, GroupOpenID: "g1"},
			session: "g:g1:m1",
			ref:     passiveRef{},
			dedup:   "",
		},
		{"friend add without id", &event.FriendAdd{UserNotice: user("")},
			"u:u1", passiveRef{}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			origin, hasOrigin := event.OriginOf(tt.ev)
			got := defaultSession(tt.ev, origin, hasOrigin)
			if tt.session == randomSession {
				if again := defaultSession(tt.ev, origin, hasOrigin); !strings.HasPrefix(got, "e:") || got == "e:" || got == again {
					t.Errorf("defaultSession = %q, then %q, want e: followed by a different random suffix each time", got, again)
				}
			} else if got != tt.session {
				t.Errorf("defaultSession = %q, want %q", got, tt.session)
			}
			ref, ok := passiveRefOf(tt.ev)
			if wantOK := tt.ref != (passiveRef{}); ref != tt.ref || ok != wantOK {
				t.Errorf("passiveRefOf = %+v, %v, want %+v, %v", ref, ok, tt.ref, wantOK)
			}
			if got := dedupID(tt.ev); got != tt.dedup {
				t.Errorf("dedupID = %q, want %q", got, tt.dedup)
			}
		})
	}
}
