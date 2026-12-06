package api

import (
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestSetGroupMemberMute(t *testing.T) {
	tests := []struct {
		name     string
		changes  []MemberMuteChange
		wantBody string
	}{
		{
			"add",
			[]MemberMuteChange{
				{Op: MuteAdd, MemberOpenID: "E5F6A1B2C3D4E5F6A1B2C3D4E5F6A1B2", ExpireAt: time.Date(2026, 8, 5, 3, 23, 5, 500_000_000, time.UTC)},
			},
			`{"members":[{"op":"add","member_openid":"E5F6A1B2C3D4E5F6A1B2C3D4E5F6A1B2","mute_expire_at":"2026-08-05T11:23:05+08:00"}]}`,
		},
		{
			"update and delete",
			[]MemberMuteChange{
				{Op: MuteUpdate, MemberOpenID: "m1", ExpireAt: time.Date(2026, 8, 6, 0, 0, 0, 0, time.FixedZone("UTC+9", 9*60*60))},
				{Op: MuteDelete, MemberOpenID: "m2"},
			},
			`{"members":[{"op":"update","member_openid":"m1","mute_expire_at":"2026-08-05T23:00:00+08:00"},{"op":"del","member_openid":"m2"}]}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, f := okClient(`{}`)
			before := slices.Clone(tt.changes)
			if err := c.SetGroupMemberMute(t.Context(), "g1", tt.changes); err != nil {
				t.Fatal(err)
			}
			want := []recorded{{method: http.MethodPost, url: testBaseURL + "/v2/groups/g1/restrict_chat_setting", auth: "QQBot tok", body: tt.wantBody}}
			if got := f.apiRequests(); !slices.Equal(got, want) {
				t.Fatalf("requests = %+v\nwant %+v", got, want)
			}
			if !reflect.DeepEqual(tt.changes, before) {
				t.Fatalf("changes = %+v after the call, want them unchanged: %+v", tt.changes, before)
			}
		})
	}
}
