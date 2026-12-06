package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/DiheMoe/ZerinoBot/message"
)

const codeDuplicateMsgSeq = 40054005

const replyAttempts = 3

const (
	cardTypeTuwen   = "tuwen"
	inputTypeTyping = 1
)

const (
	msgTypeText     = 0
	msgTypeMarkdown = 2
	msgTypeTyping   = 6
	msgTypeMedia    = 7
	msgTypeCard     = 8
)

// MessageRequest 是发送消息的参数。
// 被动回复填 MsgID 或 EventID 其一及 MsgSeq，均为空则为主动消息，同时填写或与 Wakeup 混用返回满足 errors.Is(err, ErrInvalid) 的错误。
// 仅带 MsgID 的被动回复遇网络错误或 5xx 时自动重试（最多 2 次），超出回复窗口返回满足 errors.Is(err, ErrPassiveWindowClosed) 的错误。
type MessageRequest struct {
	Message *message.Message
	MsgID   string
	EventID string
	MsgSeq  int64

	// Wakeup 标记单聊召回消息（对应 is_wakeup），群聊传入会返回错误码 40034123。
	// 官方文档说对话后 30 天内分四个时段各可发一条，这一点没有实测过。
	Wakeup bool
}

// SentMessage 是消息发送结果。
// 带 MsgID 重试时若平台返回 MsgSeq 重复，视为成功但各字段为空。
type SentMessage struct {
	ID        string
	Timestamp Time
	MsgIdx    string // 以 REFIDX_ 开头，供 [message.Message.WithReference] 引用
}

func sentMessage(f fields) SentMessage {
	return SentMessage{
		ID:        field[string](f, "id"),
		Timestamp: field[Time](f, "timestamp"),
		MsgIdx: field[struct {
			RefIdx string `json:"ref_idx"`
		}](f, "ext_info").RefIdx,
	}
}

type wireMessage struct {
	MsgType          int               `json:"msg_type"`
	Content          string            `json:"content,omitempty"`
	Markdown         *wireMarkdown     `json:"markdown,omitempty"`
	Keyboard         *message.Keyboard `json:"keyboard,omitempty"`
	Media            *wireMedia        `json:"media,omitempty"`
	Card             *wireCard         `json:"card,omitempty"`
	InputNotify      *wireInputNotify  `json:"input_notify,omitempty"`
	MessageReference *wireReference    `json:"message_reference,omitempty"`
	MsgID            string            `json:"msg_id,omitempty"`
	EventID          string            `json:"event_id,omitempty"`
	MsgSeq           int64             `json:"msg_seq,omitempty"`
	IsWakeup         bool              `json:"is_wakeup,omitempty"`
}

type wireMarkdown struct {
	Content                  string `json:"content"`
	ForceVerifyImageResource bool   `json:"force_verify_image_resource,omitempty"`
}

type wireCard struct {
	Type    string               `json:"type"`
	Content *message.CardContent `json:"content"`
}

type wireInputNotify struct {
	InputType   int   `json:"input_type"`
	InputSecond int64 `json:"input_second"`
}

type wireMedia struct {
	FileInfo string `json:"file_info"`
}

type wireReference struct {
	MessageID string `json:"message_id"`
}

// SendGroupMessage 向群发送消息，对应 POST /v2/groups/{group_openid}/messages。
// req.Message 非法或含未上传的富媒体时返回满足 errors.Is(err, message.ErrInvalid) 的错误。
func (c *Client) SendGroupMessage(ctx context.Context, groupOpenID string, req MessageRequest) (SentMessage, error) {
	return c.sendMessage(ctx, "POST /v2/groups/{group_openid}/messages", groupOpenID, req)
}

// SendC2CMessage 向单聊用户发送消息，对应 POST /v2/users/{user_openid}/messages，约定同 [Client.SendGroupMessage]。
// MsgID 也可填群消息 ID 以单聊回复发送者（官方文档说需互为好友且共用群回复窗口，没有实测过）。
func (c *Client) SendC2CMessage(ctx context.Context, userOpenID string, req MessageRequest) (SentMessage, error) {
	return c.sendMessage(ctx, "POST /v2/users/{user_openid}/messages", userOpenID, req)
}

func (c *Client) sendMessage(ctx context.Context, route, openID string, req MessageRequest) (SentMessage, error) {
	switch {
	case req.MsgID != "" && req.EventID != "":
		return SentMessage{}, invalid(route, "msg_id and event_id cannot both be set")
	case req.Wakeup && (req.MsgID != "" || req.EventID != ""):
		return SentMessage{}, invalid(route, "is_wakeup cannot be set with msg_id or event_id")
	}
	m := req.Message
	if err := m.Validate(); err != nil {
		return SentMessage{}, invalidBecause(route, err)
	}
	if m.Media != nil && m.Media.FileInfo == "" {
		return SentMessage{}, invalidBecause(route, fmt.Errorf("%w: media must be uploaded first", message.ErrInvalid))
	}
	w := wireMessage{
		Keyboard: m.Keyboard,
		MsgID:    req.MsgID,
		EventID:  req.EventID,
		MsgSeq:   req.MsgSeq,
		IsWakeup: req.Wakeup,
	}
	switch {
	case m.Markdown != "":
		w.MsgType = msgTypeMarkdown
		w.Markdown = &wireMarkdown{Content: m.Markdown, ForceVerifyImageResource: m.ForceVerifyImage}
	case m.Media != nil:
		w.MsgType = msgTypeMedia
		w.Media = &wireMedia{FileInfo: m.Media.FileInfo}
	case m.Card != nil:
		w.MsgType = msgTypeCard
		w.Card = &wireCard{Type: cardTypeTuwen, Content: m.Card}
	case m.Typing != 0:
		w.MsgType = msgTypeTyping
		w.InputNotify = &wireInputNotify{InputType: inputTypeTyping, InputSecond: int64(m.Typing / time.Second)}
	default:
		w.MsgType = msgTypeText
		w.Content = m.Content
	}
	if m.Reference != "" {
		w.MessageReference = &wireReference{MessageID: m.Reference}
	}
	if req.MsgID != "" {
		return c.sendReply(ctx, route, openID, w)
	}
	f, err := sendLenient(ctx, c, w, route, openID)
	if err != nil {
		return SentMessage{}, err
	}
	return sentMessage(f), nil
}

// 重试收到 codeDuplicateMsgSeq 说明前一次请求已送达，首次收到则照常报错。
func (c *Client) sendReply(ctx context.Context, route, openID string, w wireMessage) (SentMessage, error) {
	var sent SentMessage
	err := retry(ctx, replyAttempts, func(attempt int) error {
		f, err := sendLenient(ctx, c, w, route, openID)
		if err == nil {
			sent = sentMessage(f)
			return nil
		}
		var apiErr *Error
		if attempt > 0 && errors.As(err, &apiErr) && apiErr.Code == codeDuplicateMsgSeq {
			return nil
		}
		return err
	})
	if err != nil {
		return SentMessage{}, err
	}
	return sent, nil
}

// RecallGroupMessage 撤回机器人在群里发出的消息，对应 DELETE /v2/groups/{group_openid}/messages/{message_id}。
// 平台只允许撤回 2 分钟内发出的消息。
func (c *Client) RecallGroupMessage(ctx context.Context, groupOpenID, messageID string) error {
	return callNoBody(ctx, c, nil, "DELETE /v2/groups/{group_openid}/messages/{message_id}", groupOpenID, messageID)
}

// RecallC2CMessage 撤回机器人在单聊里发出的消息，对应 DELETE /v2/users/{user_openid}/messages/{message_id}。
func (c *Client) RecallC2CMessage(ctx context.Context, userOpenID, messageID string) error {
	return callNoBody(ctx, c, nil, "DELETE /v2/users/{user_openid}/messages/{message_id}", userOpenID, messageID)
}
