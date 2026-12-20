package zerinotest_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"go.uber.org/goleak"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/message"
	"github.com/DiheMoe/ZerinoBot/zerinotest"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func TestSent(t *testing.T) {
	buttons := &message.Keyboard{Rows: []message.Row{{Buttons: []message.Button{message.CallbackButton("火锅", "dinner:火锅")}}}}
	template := &message.Keyboard{TemplateID: "102005"}
	h := zerinotest.New(t, func(b *zerino.Bot) {
		b.OnCommand("菜单").Handle(func(c *zerino.Ctx) error {
			if _, err := c.ReplyMessage(message.Markdown("吃什么").WithKeyboard(buttons)); err != nil {
				return err
			}
			if _, err := c.ReplyMessage(message.Markdown("模板").WithKeyboard(template)); err != nil {
				return err
			}
			_, err := c.SendProactive(message.Text("主动"))
			return err
		})
		zerino.On[*event.Interaction](b).Handle(func(c *zerino.Ctx, _ *event.Interaction) error { return c.Reply("点了") })
		b.OnCommand("ask").Handle(func(c *zerino.Ctx) error {
			s, err := c.Stream(api.StreamText)
			if err != nil {
				return err
			}
			for _, part := range []string{"你", "好"} {
				if err := s.Write(c, part); err != nil {
					return err
				}
			}
			if _, err := s.Finish(c); err != nil {
				return err
			}
			return c.Reply("还有吗")
		})
	})
	h.GroupAtMessage("g1", "m1", "菜单")
	h.GroupInteraction("g1", "m1", "dinner:火锅")
	h.C2CMessage("u1", "ask")
	want := []struct {
		group, user, text, path string
		keyboard                *message.Keyboard
		passive                 bool
		msgType                 int
		byEvent                 bool // 按 event_id 而不是 msg_id 回复
		seq                     int64
	}{
		{"g1", "", "吃什么", "/v2/groups/g1/messages", buttons, true, 2, false, 1},
		{"g1", "", "模板", "/v2/groups/g1/messages", template, true, 2, false, 2},
		{"g1", "", "主动", "/v2/groups/g1/messages", nil, false, 0, false, 0},
		{"g1", "", "点了", "/v2/groups/g1/messages", nil, true, 0, true, 1},
		{"", "u1", "你好", "/v2/users/u1/stream_messages", nil, true, 0, false, 1},
		{"", "u1", "还有吗", "/v2/users/u1/messages", nil, true, 0, false, 2},
	}
	got := h.Sent()
	if len(got) != len(want) {
		t.Fatalf("Sent() = %+v, want %d messages", got, len(want))
	}
	for i, w := range want {
		g := got[i]
		if g.GroupOpenID != w.group || g.UserOpenID != w.user || g.Text != w.text || g.Request.Path != w.path ||
			!reflect.DeepEqual(g.Keyboard, w.keyboard) || g.Passive != w.passive {
			t.Errorf("Sent()[%d] = {%q %q %q %q %+v %v}, want %+v",
				i, g.GroupOpenID, g.UserOpenID, g.Text, g.Request.Path, g.Keyboard, g.Passive, w)
		}
		byMsg, byEvent := w.passive && !w.byEvent, w.passive && w.byEvent
		if g.MsgType != w.msgType || (g.MsgID != "") != byMsg || (g.EventID != "") != byEvent || g.MsgSeq != w.seq {
			t.Errorf("Sent()[%d] has msg_type %d, msg_id %q, event_id %q and msg_seq %d, want msg_type %d, msg_id set %v, event_id set %v and msg_seq %d",
				i, g.MsgType, g.MsgID, g.EventID, g.MsgSeq, w.msgType, byMsg, byEvent, w.seq)
		}
	}
	var last map[string]any
	if err := json.Unmarshal(got[4].Request.Body, &last); err != nil {
		t.Fatal(err)
	}
	if last["input_state"] != float64(10) {
		t.Fatalf("stream request = %v, want the last chunk", last)
	}
}

// 与真实的 Transport 一样，在已结束的 ctx 上发出的请求失败，也不会被记为已发送。
func TestRequestOnEndedCtxFails(t *testing.T) {
	h := zerinotest.New(t, func(b *zerino.Bot) {
		b.OnCommand("late").Handle(func(c *zerino.Ctx) error {
			ctx, cancel := context.WithCancel(c)
			cancel()
			return c.WithContext(ctx).Reply("太迟了")
		})
	})
	h.C2CMessage("u1", "late")
	if errs := h.Errors(); len(errs) != 1 || !errors.Is(errs[0], context.Canceled) {
		t.Fatalf("errors = %v, want one wrapping context.Canceled", errs)
	}
	if texts := h.Texts(); len(texts) != 0 {
		t.Fatalf("sent %q, want nothing", texts)
	}
}

func TestReusedSeqIsRejected(t *testing.T) {
	var bot *zerino.Bot
	h := zerinotest.New(t, func(b *zerino.Bot) {
		bot = b
		b.OnCommand("ask").Handle(func(c *zerino.Ctx) error { return c.Reply("想一想") })
	})
	h.GroupAtMessage("g1", "m1", "ask")
	sent := h.Sent()
	if len(sent) != 1 || sent[0].MsgSeq != 1 {
		t.Fatalf("Sent() = %+v, want one reply with msg_seq 1", sent)
	}
	to, msgID := event.Chat{GroupOpenID: "g1"}, sent[0].MsgID
	if _, err := bot.ReplyMessage(t.Context(), to, msgID, 1, message.Text("又一条")); !errors.Is(err, api.ErrDuplicateMsgSeq) {
		t.Fatalf("ReplyMessage with a used msg_seq error = %v, want ErrDuplicateMsgSeq", err)
	}
	if _, err := bot.ReplyMessage(t.Context(), to, msgID, 0, message.Text("回答")); err != nil {
		t.Fatalf("ReplyMessage with a msg_seq from the framework error = %v", err)
	}
	if _, err := bot.ReplyMessage(t.Context(), to, "another", 1, message.Text("别的消息")); err != nil {
		t.Fatalf("ReplyMessage to another message error = %v, want msg_seq to be per message", err)
	}
	if texts := h.Texts(); !reflect.DeepEqual(texts, []string{"想一想", "回答", "别的消息"}) {
		t.Fatalf("Texts() = %q, want the rejected reply left out", texts)
	}
}
