package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// ErrStreamFinished 表示流式消息已经结束，不能再发送流式分片。
var ErrStreamFinished = errors.New("api: stream finished")

// StreamContentType 是流式消息正文的格式。
type StreamContentType string

// 流式消息正文的格式，取值和平台的 content_type 字段一致。
const (
	StreamText     StreamContentType = "text"
	StreamMarkdown StreamContentType = "markdown"
)

const streamRoute = "POST /v2/users/{user_openid}/stream_messages"

const (
	inputModeReplace     = "replace"
	inputStateGenerating = 1
	inputStateFinished   = 10
)

type streamChunk struct {
	InputMode   string            `json:"input_mode"`
	InputState  int               `json:"input_state"`
	Index       int               `json:"index"`
	ContentType StreamContentType `json:"content_type"`
	ContentRaw  string            `json:"content_raw"`
	MsgID       string            `json:"msg_id,omitempty"`
	EventID     string            `json:"event_id,omitempty"`
	StreamMsgID string            `json:"stream_msg_id,omitempty"`
	MsgSeq      int64             `json:"msg_seq,omitempty"`
}

// Stream 是一条发送中的单聊流式消息，由 [Client.NewC2CStream] 创建，不能被多个 goroutine 同时使用。
// 每次 [Stream.Write] 立即发送一个流式分片（不合并、不限速、不自动重试），最后用 [Stream.Finish] 结束，超出回复窗口返回满足 errors.Is(err, ErrPassiveWindowClosed) 的错误。
type Stream struct {
	client     *Client
	userOpenID string
	chunk      streamChunk
	text       strings.Builder
	finished   bool

	msgIdx    string
	timestamp Time
}

// StreamOptions 是流式消息各流式分片共用的参数，被动回复填 MsgID 或 EventID 其一及 MsgSeq。
type StreamOptions struct {
	ContentType StreamContentType
	MsgID       string
	EventID     string
	MsgSeq      int64
}

// NewC2CStream 创建发给单聊用户的流式消息，参数非法时返回满足 errors.Is(err, ErrInvalid) 的错误。
func (c *Client) NewC2CStream(userOpenID string, opts StreamOptions) (*Stream, error) {
	if _, _, err := fillPath(streamRoute, userOpenID); err != nil {
		return nil, err
	}
	if opts.ContentType != StreamText && opts.ContentType != StreamMarkdown {
		return nil, invalid(streamRoute, "content_type must be text or markdown")
	}
	if opts.MsgID != "" && opts.EventID != "" {
		return nil, invalid(streamRoute, "msg_id and event_id cannot both be set")
	}
	chunk := streamChunk{
		InputMode:   inputModeReplace,
		ContentType: opts.ContentType,
		MsgID:       opts.MsgID,
		EventID:     opts.EventID,
		MsgSeq:      opts.MsgSeq,
	}
	return &Stream{client: c, userOpenID: userOpenID, chunk: chunk}, nil
}

// Write 追加 delta 并发送全量累计正文作为流式分片，对应 POST /v2/users/{user_openid}/stream_messages。
// 失败时 delta 已保留在正文内，重试传入空串即可，首片若响应缺 ID 会报错且重试可能触发 40054005。
// 正文为空返回满足 errors.Is(err, ErrInvalid) 的错误，已结束后返回 [ErrStreamFinished]。
func (s *Stream) Write(ctx context.Context, delta string) error {
	if s.finished {
		return ErrStreamFinished
	}
	s.text.WriteString(delta)
	_, err := s.send(ctx, inputStateGenerating)
	return err
}

// Finish 发送最后一个流式分片并结束消息，对应 POST /v2/users/{user_openid}/stream_messages。
// 失败时可继续调用 Finish 或 Write，正文为空返回满足 errors.Is(err, ErrInvalid) 的错误，已结束后返回 [ErrStreamFinished]。
func (s *Stream) Finish(ctx context.Context) (SentMessage, error) {
	if s.finished {
		return SentMessage{}, ErrStreamFinished
	}
	sent, err := s.send(ctx, inputStateFinished)
	if err != nil {
		return SentMessage{}, err
	}
	s.finished = true
	if sent.ID == "" {
		sent.ID = s.chunk.StreamMsgID
	}
	if sent.MsgIdx == "" {
		sent.MsgIdx = s.msgIdx
	}
	if sent.Timestamp.IsZero() {
		sent.Timestamp = s.timestamp
	}
	return sent, nil
}

// ID 返回首片成功后平台返回的流式消息 ID，之前为空字符串。
func (s *Stream) ID() string { return s.chunk.StreamMsgID }

func (s *Stream) send(ctx context.Context, state int) (SentMessage, error) {
	if s.text.Len() == 0 {
		return SentMessage{}, invalid(streamRoute, "content_raw is empty")
	}
	chunk := s.chunk
	chunk.InputState = state
	chunk.ContentRaw = s.text.String()
	f, err := sendLenient(ctx, s.client, chunk, streamRoute, s.userOpenID)
	if err != nil {
		return SentMessage{}, err
	}
	sent := sentMessage(f)
	if s.chunk.StreamMsgID == "" {
		if sent.ID == "" && state != inputStateFinished {
			return SentMessage{}, fmt.Errorf("api: %s: response has no id", streamRoute)
		}
		s.chunk.StreamMsgID = sent.ID
	}
	s.chunk.Index++
	if s.msgIdx == "" {
		s.msgIdx = sent.MsgIdx
	}
	if s.timestamp.IsZero() {
		s.timestamp = sent.Timestamp
	}
	return sent, nil
}
