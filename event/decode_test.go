package event_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/DiheMoe/ZerinoBot/event"
)

const (
	sampleMsgIdx    = "REFIDX_idx0000000000000000000000000000000000+/0000000000000000000000000000000000000000000000000000000000000000000"
	sampleRefMsgIdx = "REFIDX_ref0000000000000000000000000000000000+/0000000000000000000000000000000000000000000000000000000000000000000"
)

func load(t *testing.T, name string) *event.Payload {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var p event.Payload
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}
	return &p
}

func show(e event.Event) string {
	d, err := json.Marshal(e)
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("%T ID %q %s", e, e.ID(), d)
}

func TestDecode(t *testing.T) {
	at := func(s string) event.Time {
		tm, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return event.Time{Time: tm.UTC()}
	}
	unix := func(sec int64) event.Time { return event.Time{Time: time.Unix(sec, 0).UTC()} }
	measuredMember := event.Author{
		ID:             "MEMBEROPENID000000000000000000001",
		MemberOpenID:   "MEMBEROPENID000000000000000000001",
		UnionOpenID:    "UNIONOPENID000000000000000000001",
		Username:       "测试用户",
		Avatar:         "https://example.com/avatar.png",
		MemberRole:     "admin",
		MemberNickname: "群昵称",
	}
	measuredUser := event.Author{
		ID:          "USEROPENID00000000000000000000001",
		UserOpenID:  "USEROPENID00000000000000000000001",
		UnionOpenID: "UNIONOPENID000000000000000000001",
		Username:    "测试用户",
		Avatar:      "https://example.com/avatar.png",
	}
	tests := []struct {
		file string
		want event.Event
	}{
		{"group_at_message.json", &event.GroupAtMessage{
			Meta: event.Meta{EventID: "GROUP_AT_MESSAGE_CREATE:e1"},
			Message: event.Message{
				MsgID: "ROBOT1.0_yyyy",
				Author: event.Author{
					ID:           "C3D4E5F6A1B2C3D4E5F6A1B2C3D4E5F6",
					MemberOpenID: "C3D4E5F6A1B2C3D4E5F6A1B2C3D4E5F6",
					MemberRole:   "member",
					Username:     "小红",
				},
				Content:     " 看看这张风景照 ",
				MessageType: event.MessageText,
				Timestamp:   at("2026-07-21T10:05:00+08:00"),
				Attachments: []event.Attachment{{
					ContentType: "image/jpeg",
					Filename:    "photo.jpg",
					URL:         "https://multimedia.nt.qq.com.cn/download?fileid=xxx",
					Width:       1920,
					Height:      1080,
					Size:        256000,
				}},
			},
			GroupOpenID: "B2C3D4E5F6A1B2C3D4E5F6A1B2C3D4E5",
		}},
		{"group_at_message_quote.json", &event.GroupAtMessage{
			Meta: event.Meta{EventID: "GROUP_AT_MESSAGE_CREATE:quote0001"},
			Message: event.Message{
				MsgID:     "ROBOT1.0_groupquote0001",
				Content:   "  s2 b 引用",
				Timestamp: at("2026-12-01T16:09:42+08:00"),
				Author:    measuredMember,
				MessageScene: event.MessageScene{Source: "default", Ext: []string{
					"ref_msg_idx=" + sampleRefMsgIdx,
					"msg_idx=" + sampleMsgIdx,
					"auth_token=TOKEN000000000000000000000000000000",
				}},
				MessageType: event.MessageQuote,
				Elements:    []event.MsgElement{{MsgIdx: sampleRefMsgIdx, MessageType: event.MessageQuote, Content: "被引用的那条消息"}},
			},
			GroupOpenID:      "GROUPOPENID0000000000000000000001",
			UnionGroupOpenID: "UNIONGROUPOPENID0000000000000001",
		}},
		{"group_message_at_bot.json", &event.GroupMessage{
			Meta: event.Meta{EventID: "GROUP_MESSAGE_CREATE:atbot0001"},
			Message: event.Message{
				MsgID:        "ROBOT1.0_groupatbot0001",
				Content:      "<@BOTOPENID0000000000000000000001> t whoami",
				Timestamp:    at("2026-12-04T10:20:30+08:00"),
				Author:       measuredMember,
				MessageScene: event.MessageScene{Source: "default", Ext: []string{"msg_idx=" + sampleMsgIdx}},
				MessageType:  event.MessageText,
			},
			GroupOpenID: "GROUPOPENID0000000000000000000001",
			Mentions: []event.Mention{{
				ID:             "BOTOPENID0000000000000000000001",
				MemberOpenID:   "BOTOPENID0000000000000000000001",
				Username:       "测试机器人",
				MemberNickname: "机器人昵称",
				MemberRole:     "admin",
				Bot:            true,
				IsYou:          true,
				Scope:          "single",
			}},
		}},
		{"c2c_message_ark.json", &event.C2CMessage{
			Meta: event.Meta{EventID: "C2C_MESSAGE_CREATE:ark0003"},
			Message: event.Message{
				MsgID:        "ROBOT1.0_c2cark0003",
				Content:      "[卡片消息] 图文H5\n摘要: [分享]一首歌\ntitle: 一首歌\ndesc: 一位歌手\njump_url: https://example.com/song\ntag: QQ音乐",
				Timestamp:    at("2026-12-01T16:10:59+08:00"),
				Author:       measuredUser,
				MessageScene: event.MessageScene{Source: "default", Ext: []string{"msg_idx=" + sampleMsgIdx}},
				MessageType:  event.MessageArk,
				Ark: &event.ArkData{
					Prompt:  "[分享]一首歌",
					ArkType: "tuwen",
					ArkName: "图文H5",
					Fields:  map[string]any{"desc": "一位歌手", "jump_url": "https://example.com/song", "tag": "QQ音乐", "title": "一首歌"},
				},
			},
		}},
		{"interaction_group.json", &event.Interaction{
			Meta:          event.Meta{EventID: "INTERACTION_CREATE:06915133-7aef-46ed-94f7-c50939e285ae"},
			ApplicationID: "102000001",
			ChatType:      1,
			Data: event.InteractionData{
				Resolved: event.InteractionResolved{ButtonData: "eyJjb21tYW5kIjogInNhbXBsZSJ9", ButtonID: "btn1"},
				Type:     11,
			},
			GroupMemberOpenID: "A1B2C3D4E5F6A1B2C3D4E5F6A1B2C3D4",
			GroupOpenID:       "B2C3D4E5F6A1B2C3D4E5F6A1B2C3D4E5",
			InteractionID:     "06915133-7aef-46ed-94f7-c50939e285ae",
			Scene:             event.SceneGroup,
			Timestamp:         at("2026-07-20T21:53:54+08:00"),
			Kind:              event.InteractionButton,
			Version:           1,
		}},
		{"interaction_authorize.json", &event.Interaction{
			Meta:          event.Meta{EventID: "INTERACTION_CREATE:c30c003e-9454-4450-8e5e-665267c088c4"},
			ApplicationID: "102000002",
			Data: event.InteractionData{Resolved: event.InteractionResolved{
				AuthorizeData: event.AuthorizeData{OptScene: "setting", Scope: "c2c_push"},
			}},
			InteractionID: "c30c003e-9454-4450-8e5e-665267c088c4",
			Scene:         event.SceneC2C,
			Timestamp:     at("2026-07-20T21:54:38+08:00"),
			Kind:          18,
			UserOpenID:    "A1B2C3D4E5F6A1B2C3D4E5F6A1B2C3D4",
			Version:       1,
		}},
		{"interaction_type20.json", &event.Interaction{
			Meta:          event.Meta{EventID: "INTERACTION_CREATE:54035408-0000-43de-8dd2-000000000003"},
			InteractionID: "54035408-0000-43de-8dd2-000000000003",
			Kind:          20,
			Data:          event.InteractionData{Type: 2001},
			Version:       1,
			GroupOpenID:   "GROUPOPENID0000000000000000000001",
			Scene:         event.SceneGroup,
			Timestamp:     at("2026-12-01T16:15:21+08:00"),
		}},
		{"group_add_robot.json", &event.GroupAddRobot{GroupNotice: event.GroupNotice{
			Meta:           event.Meta{EventID: "GROUP_ADD_ROBOT:e3"},
			GroupOpenID:    "A1B2C3D4E5F6A1B2C3D4E5F6A1B2C3D4",
			OpMemberOpenID: "B1B2C3D4E5F6A1B2C3D4E5F6A1B2C3D4",
			Timestamp:      unix(1784570534),
		}}},
		{"group_member_add.json", &event.GroupMemberAdd{
			Meta:             event.Meta{EventID: "GROUP_MEMBER_ADD:9b3fe4c8-0000-4dfc-ae53-000000000002"},
			Timestamp:        unix(1796112877),
			GroupOpenID:      "GROUPOPENID0000000000000000000001",
			MemberOpenID:     "MEMBEROPENID000000000000000000001",
			UnionOpenID:      "UNIONOPENID000000000000000000001",
			UnionGroupOpenID: "UNIONGROUPOPENID0000000000000001",
		}},
		{"group_member_remove.json", &event.GroupMemberRemove{
			Meta:             event.Meta{EventID: "GROUP_MEMBER_REMOVE:1d8b7928-0000-4fce-b9e4-000000000001"},
			Timestamp:        unix(1796112864),
			GroupOpenID:      "GROUPOPENID0000000000000000000001",
			MemberOpenID:     "MEMBEROPENID000000000000000000001",
			UnionOpenID:      "UNIONOPENID000000000000000000001",
			UnionGroupOpenID: "UNIONGROUPOPENID0000000000000001",
		}},
		{"group_member_remove_doc.json", &event.GroupMemberRemove{
			Meta:         event.Meta{EventID: "GROUP_MEMBER_REMOVE:e11"},
			Timestamp:    unix(1784276759),
			GroupOpenID:  "B2C3D4E5F6A1B2C3D4E5F6A1B2C3D4E5",
			MemberOpenID: "C3D4E5F6A1B2C3D4E5F6A1B2C3D4E5F6",
			UserOpenID:   "C3D4E5F6A1B2C3D4E5F6A1B2C3D4E5F6",
		}},
		{"group_join_request_invited.json", &event.GroupJoinRequest{
			Meta:        event.Meta{EventID: "GROUP_JOIN_REQUEST:e9"},
			GroupOpenID: "B2C3D4E5F6A1B2C3D4E5F6A1B2C3D4E5",
			JoinRequest: event.JoinRequest{
				JoinRequestID: "JOINREQUEST_yyyyyyyyyyyyyyyyyyyyyyyyyyyyyyyy",
				MemberOpenID:  "D4E5F6A1B2C3D4E5F6A1B2C3D4E5F6A1",
				Username:      "小红",
				ApplyAt:       at("2026-08-05T16:36:32+08:00"),
				ApplySource:   "invited",
				InvitedBy:     "C3D4E5F6A1B2C3D4E5F6A1B2C3D4E5F6",
			},
		}},
		{"group_join_request_auto_approved.json", &event.GroupJoinRequest{
			Meta:        event.Meta{EventID: "GROUP_JOIN_REQUEST:e10"},
			GroupOpenID: "B2C3D4E5F6A1B2C3D4E5F6A1B2C3D4E5",
			JoinRequest: event.JoinRequest{
				JoinRequestID: "JOINREQUEST_zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz",
				MemberOpenID:  "C3D4E5F6A1B2C3D4E5F6A1B2C3D4E5F6",
				Username:      "小明",
				ApplyAt:       at("2026-08-05T17:32:52+08:00"),
				ApplySource:   "self_apply",
				VerifyInfo:    event.VerifyInfo{Method: "verify_message", VerifyMessage: "健健康康"},
			},
			AutoApproved: &event.AutoApproved{StrategyID: "st_7c0b77d442"},
		}},
		{"friend_add.json", &event.FriendAdd{
			UserNotice: event.UserNotice{
				Meta:       event.Meta{EventID: "FRIEND_ADD:e4"},
				UserOpenID: "A1B2C3D4E5F6A1B2C3D4E5F6A1B2C3D4",
				Timestamp:  unix(1784570600),
			},
			Scene:      2003,
			SceneParam: "callback_abc123",
			Author:     event.FriendAuthor{UnionOpenID: "F6A1B2C3D4E5F6A1B2C3D4E5F6A1B2C3"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			got, err := event.Decode(load(t, tt.file))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Decode returned\n%s\nwant\n%s", show(got), show(tt.want))
			}
		})
	}
}

func TestEncodeDecodeRoundTripEveryField(t *testing.T) {
	for _, typ := range []string{
		event.TypeGroupAtMessage, event.TypeGroupMessage, event.TypeC2CMessage, event.TypeInteraction,
		event.TypeGroupAddRobot, event.TypeGroupDelRobot, event.TypeGroupMsgReject, event.TypeGroupMsgReceive,
		event.TypeGroupMemberAdd, event.TypeGroupMemberRemove, event.TypeGroupJoinRequest,
		event.TypeFriendAdd, event.TypeFriendDel, event.TypeC2CMsgReject, event.TypeC2CMsgReceive,
		"SOME_FUTURE_EVENT",
	} {
		t.Run(typ, func(t *testing.T) {
			empty, err := event.Decode(&event.Payload{Op: event.OpDispatch, Type: typ, Data: json.RawMessage(`{}`)})
			if err != nil {
				t.Fatal(err)
			}
			if got := empty.Type(); got != typ {
				t.Fatalf("Type() = %q, want %q", got, typ)
			}
			if typ == "SOME_FUTURE_EVENT" {
				if _, ok := empty.(*event.Unknown); !ok {
					t.Fatalf("Decode returned %T, want *event.Unknown", empty)
				}
			}
			v := reflect.New(reflect.TypeOf(empty).Elem())
			var f filler
			f.fill(v.Elem())
			want := v.Interface().(event.Event)
			d, err := json.Marshal(want)
			if err != nil {
				t.Fatal(err)
			}
			got, err := event.Decode(&event.Payload{Op: event.OpDispatch, ID: want.ID(), Type: want.Type(), Data: d})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("after encoding to %s\ngot  %+v\nwant %+v", d, got, want)
			}
		})
	}
}

type filler struct {
	n    int
	path []reflect.Type // 正在填的结构体类型，从外到内
}

func (f *filler) fill(v reflect.Value) {
	f.n++
	switch {
	case v.Type() == reflect.TypeFor[event.Time]():
		v.Set(reflect.ValueOf(event.Time{Time: time.Date(2026, 12, 3, 8, 0, f.n, 0, time.UTC)}))
		return
	case v.Type() == reflect.TypeFor[json.RawMessage]():
		v.SetBytes([]byte(`{"k":"raw` + strconv.Itoa(f.n) + `"}`))
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString("s" + strconv.Itoa(f.n))
	case reflect.Int, reflect.Int64:
		v.SetInt(int64(f.n))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Interface:
		v.Set(reflect.ValueOf("s" + strconv.Itoa(f.n)))
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		f.fill(v.Elem())
	case reflect.Slice:
		if slices.Contains(f.path, v.Type().Elem()) {
			return
		}
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		f.fill(v.Index(0))
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		elem := reflect.New(v.Type().Elem()).Elem()
		f.fill(elem)
		v.SetMapIndex(reflect.ValueOf("k"), elem)
	case reflect.Struct:
		f.path = append(f.path, v.Type())
		for i := range v.NumField() {
			f.fill(v.Field(i))
		}
		f.path = f.path[:len(f.path)-1]
	default:
		panic("filler: unexpected kind " + v.Kind().String())
	}
}

func FuzzDecode(f *testing.F) {
	files, err := filepath.Glob(filepath.Join("testdata", "*.json"))
	if err != nil {
		f.Fatal(err)
	}
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var p event.Payload
		if json.Unmarshal(data, &p) != nil {
			return
		}
		e, err := event.Decode(&p)
		if err != nil {
			return
		}
		if m, ok := event.MessageOf(e); ok {
			_, _ = m.MessageScene.MsgIdx(), m.MessageScene.RefMsgIdx()
		}
	})
}
