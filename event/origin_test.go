package event_test

import (
	"testing"

	"github.com/DiheMoe/ZerinoBot/event"
)

// 用实测推送样本检查群交互的来源，群服务设置交互（type 20）不带 group_member_openid。
func TestOriginOfGroupInteractions(t *testing.T) {
	for _, tc := range []struct {
		file   string
		want   event.Origin
		sender string
	}{
		{"interaction_group.json", event.Origin{
			Chat:         event.Chat{GroupOpenID: "B2C3D4E5F6A1B2C3D4E5F6A1B2C3D4E5"},
			MemberOpenID: "A1B2C3D4E5F6A1B2C3D4E5F6A1B2C3D4",
		}, "A1B2C3D4E5F6A1B2C3D4E5F6A1B2C3D4"},
		{"interaction_type20.json", event.Origin{
			Chat: event.Chat{GroupOpenID: "GROUPOPENID0000000000000000000001"},
		}, ""},
	} {
		ev, err := event.Decode(load(t, tc.file))
		if err != nil {
			t.Fatal(err)
		}
		got, ok := event.OriginOf(ev)
		if !ok || got != tc.want {
			t.Errorf("OriginOf(%s) = %+v, %v; want %+v, true", tc.file, got, ok, tc.want)
		}
		if s := event.SenderOf(ev); s != tc.sender {
			t.Errorf("SenderOf(%s) = %q, want %q", tc.file, s, tc.sender)
		}
	}
}
