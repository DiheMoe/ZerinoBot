package zerino

import (
	"context"
	"fmt"

	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/message"
)

type passiveRef struct {
	msgID   string
	eventID string
}

// 缺少 msg_id 和 event_id 的请求会被平台当成主动消息，所以空 ID 须返回 false。
func passiveRefOf(ev event.Event) (passiveRef, bool) {
	if m, ok := event.MessageOf(ev); ok {
		return passiveRef{msgID: m.MsgID}, m.MsgID != ""
	}
	var ref passiveRef
	switch e := ev.(type) {
	case *event.Interaction:
		if !e.NeedsResponse() {
			return passiveRef{}, false
		}
		ref.eventID = e.ID()
	case *event.GroupAddRobot, *event.GroupMsgReceive, *event.C2CMsgReceive, *event.FriendAdd:
		ref.eventID = e.ID()
	case *event.GroupMemberAdd:
		// 实测成员进群事件可用 event_id 被动回复。
		ref.eventID = e.ID()
	case *event.GroupMemberRemove, *event.GroupJoinRequest:
		// 实测退群返回 40034027，入群申请未实测，均按不可回复处理。
		return passiveRef{}, false
	default:
		return passiveRef{}, false
	}
	return ref, ref.eventID != ""
}

// Reply 用一条文本消息被动回复当前事件，是 [Ctx.ReplyMessage] 的简写。
func (c *Ctx) Reply(text string) error {
	_, err := c.ReplyMessage(message.Text(text))
	return err
}

// ReplyMessage 被动回复当前事件并返回发送结果，超出平台回复窗口返回包装了 [ErrPassiveWindowClosed] 的错误，事件不可回复返回 [ErrNotReplyable]。
// 未上传的富媒体会在副本上自动上传，复用已上传文件请用 [message.Uploaded]。
// 回复用户消息遇网络错误或 5xx 时自动重试，详见 [api.SentMessage]。
func (c *Ctx) ReplyMessage(m *message.Message) (api.SentMessage, error) {
	if err := m.Validate(); err != nil {
		return api.SentMessage{}, fmt.Errorf("zerino: reply: %w", err)
	}
	ref, ok := passiveRefOf(c.ev)
	if !ok || !c.hasOrigin {
		return api.SentMessage{}, ErrNotReplyable
	}
	m, err := c.bot.upload(c, c.origin.Chat, m)
	if err != nil {
		return api.SentMessage{}, err
	}
	sent, err := c.bot.send(c, c.origin.Chat, api.MessageRequest{Message: m, MsgID: ref.msgID, EventID: ref.eventID, MsgSeq: c.seq.Add(1)})
	if err == nil && m.Typing == 0 {
		c.recordSent(c, sent)
	}
	return sent, err
}

// SendProactive 向当前事件所在的群或单聊发送主动消息，缺少目标时返回 [ErrNoChat]，其余规则见 [Bot.SendProactive]。
func (c *Ctx) SendProactive(m *message.Message) (api.SentMessage, error) {
	sent, err := c.bot.SendProactive(c, c.origin.Chat, m)
	if err == nil && m.Typing == 0 {
		c.recordSent(c, sent)
	}
	return sent, err
}

// SendProactive 向 to 指定的群或单聊发送主动消息，消耗平台主动消息配额，to 为空时返回 [ErrNoChat]。
// 处理事件时优先用 [Ctx.SendProactive] 以记入 [Ctx.SentMessages]。
// 群主动消息需平台授予权限（发消息接口的群主动消息响应没有实测过）。
func (b *Bot) SendProactive(ctx context.Context, to event.Chat, m *message.Message) (api.SentMessage, error) {
	if err := m.Validate(); err != nil {
		return api.SentMessage{}, fmt.Errorf("zerino: send proactive message: %w", err)
	}
	if to.GroupOpenID == "" && to.UserOpenID == "" {
		return api.SentMessage{}, ErrNoChat
	}
	m, err := b.upload(ctx, to, m)
	if err != nil {
		return api.SentMessage{}, err
	}
	return b.send(ctx, to, api.MessageRequest{Message: m})
}

// Stream 针对当前单聊事件开启一条被动回复流式消息，用法与风险见 [api.Stream]。
// 非可回复的单聊事件返回 [ErrNotReplyable]，contentType 非 [api.StreamText] 或 [api.StreamMarkdown] 返回包装了 [api.ErrInvalid] 的错误。
func (c *Ctx) Stream(contentType api.StreamContentType) (*Stream, error) {
	ref, ok := passiveRefOf(c.ev)
	if !ok || c.origin.UserOpenID == "" {
		return nil, ErrNotReplyable
	}
	s, err := c.bot.api.NewC2CStream(c.origin.UserOpenID, api.StreamOptions{
		ContentType: contentType,
		MsgID:       ref.msgID,
		EventID:     ref.eventID,
		MsgSeq:      c.seq.Add(1),
	})
	if err != nil {
		return nil, fmt.Errorf("zerino: stream: %w", err)
	}
	return &Stream{stream: s, c: c}, nil
}

// Stream 是 [Ctx.Stream] 开启的单聊流式消息，Finish 成功后会记入 [Ctx.SentMessages]，不能被多个 goroutine 同时使用。
type Stream struct {
	stream *api.Stream
	c      *Ctx
}

// Write 追加 delta 并发送一个流式分片，见 [api.Stream.Write]。
func (s *Stream) Write(ctx context.Context, delta string) error {
	return s.stream.Write(ctx, delta)
}

// Finish 发送最后一个流式分片并结束流式消息，见 [api.Stream.Finish]。
func (s *Stream) Finish(ctx context.Context) (api.SentMessage, error) {
	sent, err := s.stream.Finish(ctx)
	if err == nil {
		s.c.recordSent(ctx, sent)
	}
	return sent, err
}

// ID 返回流式消息 ID，见 [api.Stream.ID]。
func (s *Stream) ID() string { return s.stream.ID() }

func (b *Bot) send(ctx context.Context, to event.Chat, req api.MessageRequest) (api.SentMessage, error) {
	if to.GroupOpenID != "" {
		return b.api.SendGroupMessage(ctx, to.GroupOpenID, req)
	}
	return b.api.SendC2CMessage(ctx, to.UserOpenID, req)
}

func (b *Bot) upload(ctx context.Context, to event.Chat, m *message.Message) (*message.Message, error) {
	if m.Media == nil || m.Media.FileInfo != "" {
		return m, nil
	}
	req := api.MediaUpload{Media: *m.Media}
	var up api.UploadedMedia
	var err error
	if to.GroupOpenID != "" {
		up, err = b.api.UploadGroupMedia(ctx, to.GroupOpenID, req)
	} else {
		up, err = b.api.UploadC2CMedia(ctx, to.UserOpenID, req)
	}
	if err != nil {
		return nil, fmt.Errorf("zerino: upload media: %w", err)
	}
	media := *m.Media
	media.FileInfo = up.FileInfo
	cp := *m
	cp.Media = &media
	return &cp, nil
}

// RespondInteraction 显式回应当前交互事件，未调用时 zerino 会在 handler 返回后自动回应按钮和快捷菜单交互。
// 请求使用 [Detached] 派生的 5 秒 ctx，非交互事件返回 [ErrNotInteraction]，已回应过返回 [ErrAlreadyResponded]。
func (c *Ctx) RespondInteraction(code api.InteractionCode) error {
	e, ok := c.ev.(*event.Interaction)
	if !ok {
		return ErrNotInteraction
	}
	if !c.responded.CompareAndSwap(false, true) {
		return ErrAlreadyResponded
	}
	ctx, cancel := Detached(c.ctx)
	defer cancel()
	return c.bot.api.RespondInteraction(ctx, e.InteractionID, code)
}

func (c *Ctx) autoRespond(succeeded bool) {
	e, ok := c.ev.(*event.Interaction)
	if !ok || !e.NeedsResponse() || !c.responded.CompareAndSwap(false, true) {
		return
	}
	code := api.InteractionOK
	if !succeeded {
		code = api.InteractionFailed
	}
	ctx, cancel := Detached(c.ctx)
	defer cancel()
	if err := c.bot.api.RespondInteraction(ctx, e.InteractionID, code); err != nil {
		c.Logger().WarnContext(ctx, "respond to interaction", "err", err)
	}
}
