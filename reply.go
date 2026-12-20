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
// msg_seq 从这条消息的计数取号，规则见 [Bot.ReserveSeqs]。
func (c *Ctx) ReplyMessage(m *message.Message) (api.SentMessage, error) {
	if err := m.Validate(); err != nil {
		return api.SentMessage{}, fmt.Errorf("zerino: reply: %w", err)
	}
	ref, ok := passiveRefOf(c.ev)
	if !ok || !c.hasOrigin {
		return api.SentMessage{}, ErrNotReplyable
	}
	seq, err := c.nextSeq(ref)
	if err != nil {
		return api.SentMessage{}, err
	}
	sent, err := c.bot.reply(c, c.origin.Chat, ref, seq, m)
	if err == nil && m.Typing == 0 {
		c.recordSent(c, sent)
	}
	return sent, err
}

// ReplyMessage 在事件处理函数之外被动回复 to 中 msgID 指向的用户消息，例如处理函数返回以后才得出的回答。
// 与 [Ctx.ReplyMessage] 一样先校验 m，并在副本上自动上传未上传的富媒体。
//
// seq 是这次回复的 msg_seq，平台拒收同一条消息上用过的序号。
// seq 传 0 时从这条消息的计数取号，这是推荐的用法，规则见 [Bot.ReserveSeqs]。
// seq 传正数时使用调用方给的序号，它不经过计数，须避开计数从 1 开始依次分配的序号。
//
// 遇网络错误或 5xx 时自动重试（规则见 [api.MessageRequest]），重试沿用同一个 seq。
// 重试时平台返回序号已用，按 [api.ErrDuplicateMsgSeq] 的说明视为成功，这时返回值各字段为空。
//
// 超出平台回复窗口返回包装了 [ErrPassiveWindowClosed] 的错误，to 为空返回 [ErrNoChat]，msgID 为空返回 [ErrNotReplyable]，seq 小于 0 返回错误。
// 开启 [WithTriggeredMessages] 时，发出的消息记入 msgID 的 [Bot.TriggeredMessages]。
func (b *Bot) ReplyMessage(ctx context.Context, to event.Chat, msgID string, seq int64, m *message.Message) (api.SentMessage, error) {
	if err := m.Validate(); err != nil {
		return api.SentMessage{}, fmt.Errorf("zerino: reply: %w", err)
	}
	if to.GroupOpenID == "" && to.UserOpenID == "" {
		return api.SentMessage{}, ErrNoChat
	}
	// 没有 msg_id 的请求会被平台当作主动消息，不能悄悄消耗主动消息配额。
	if msgID == "" {
		return api.SentMessage{}, ErrNotReplyable
	}
	if seq < 0 {
		return api.SentMessage{}, fmt.Errorf("zerino: reply: msg_seq %d is negative", seq)
	}
	ref := passiveRef{msgID: msgID}
	if seq == 0 {
		var err error
		if seq, err = b.reserveSeqs(ctx, ref, 1); err != nil {
			return api.SentMessage{}, err
		}
	}
	sent, err := b.reply(ctx, to, ref, seq, m)
	if err == nil && m.Typing == 0 && b.cfg.triggeredMessages {
		if err := b.recordTriggered(ctx, msgID, sent); err != nil {
			b.cfg.logger.WarnContext(ctx, "record triggered message", "appid", b.appID, "err", err)
		}
	}
	return sent, err
}

// Upload 把 m 中未上传的富媒体上传到 to 指定的群或单聊，返回填好 FileInfo 的副本，m 本身不变。
// 发送时会自动上传，单独上传用于分清上传失败与发送失败，或者把一次上传的结果用于多次发送，例如被动回复被拒后改发主动消息。
// 上传的结果只能发到同一个群或单聊，并且会过期（见 [api.UploadedMedia] 的 TTL），适合马上发出。
// m 没有富媒体或已经上传过时原样返回 m，m 不合法时返回满足 errors.Is(err, message.ErrInvalid) 的错误，to 为空返回 [ErrNoChat]。
func (b *Bot) Upload(ctx context.Context, to event.Chat, m *message.Message) (*message.Message, error) {
	if err := m.Validate(); err != nil {
		return nil, fmt.Errorf("zerino: upload media: %w", err)
	}
	if to.GroupOpenID == "" && to.UserOpenID == "" {
		return nil, ErrNoChat
	}
	return b.upload(ctx, to, m)
}

// reply 上传 m 中未上传的富媒体并用 seq 被动回复 ref，校验和记录由调用方负责。
func (b *Bot) reply(ctx context.Context, to event.Chat, ref passiveRef, seq int64, m *message.Message) (api.SentMessage, error) {
	m, err := b.upload(ctx, to, m)
	if err != nil {
		return api.SentMessage{}, err
	}
	return b.send(ctx, to, api.MessageRequest{Message: m, MsgID: ref.msgID, EventID: ref.eventID, MsgSeq: seq})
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
	seq, err := c.nextSeq(ref)
	if err != nil {
		return nil, fmt.Errorf("zerino: stream: %w", err)
	}
	s, err := c.bot.api.NewC2CStream(c.origin.UserOpenID, api.StreamOptions{
		ContentType: contentType,
		MsgID:       ref.msgID,
		EventID:     ref.eventID,
		MsgSeq:      seq,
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
