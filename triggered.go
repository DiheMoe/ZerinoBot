package zerino

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/store"
)

const triggeredTTL = 60 * time.Minute

// triggeredMessage 是触发记录在 Store 里的格式，不复用 api.SentMessage，免得改了 API 类型的字段名时格式悄悄跟着变，读不出别的版本写下的记录。
type triggeredMessage struct {
	ID        string    `json:"id"`
	Timestamp time.Time `json:"timestamp,omitzero"`
	MsgIdx    string    `json:"msg_idx,omitempty"`
}

// SentMessages 返回处理当前事件时通过 [Ctx.Reply]、[Ctx.ReplyMessage]、[Ctx.SendProactive] 及 [Stream.Finish] 成功发出的消息（按发送顺序，不含 [message.Typing]）。
// 需要跨事件或跨实例查询时，配合 [WithTriggeredMessages] 使用。
func (c *Ctx) SentMessages() []api.SentMessage {
	s := c.eventState
	s.sentMu.Lock()
	defer s.sentMu.Unlock()
	return slices.Clone(s.sent)
}

func (c *Ctx) recordSent(ctx context.Context, sent api.SentMessage) {
	s := c.eventState
	s.sentMu.Lock()
	s.sent = append(s.sent, sent)
	s.sentMu.Unlock()
	if !c.bot.cfg.triggeredMessages {
		return
	}
	m, ok := event.MessageOf(c.ev)
	if !ok || m.MsgID == "" {
		return
	}
	if err := c.bot.recordTriggered(ctx, m.MsgID, sent); err != nil {
		c.Logger().WarnContext(ctx, "record triggered message", "err", err)
	}
}

func (b *Bot) recordTriggered(ctx context.Context, msgID string, sent api.SentMessage) error {
	ctx, cancel := Detached(ctx)
	defer cancel()
	m := triggeredMessage{ID: sent.ID, Timestamp: sent.Timestamp.Time, MsgIdx: sent.MsgIdx}
	for {
		raw, msgs, err := b.loadTriggered(ctx, msgID)
		if err != nil {
			return err
		}
		updated, err := json.Marshal(append(msgs, m))
		if err != nil {
			return fmt.Errorf("encode triggered messages: %w", err)
		}
		ok, err := b.triggeredStore.CompareAndSwap(ctx, msgID, raw, updated, triggeredTTL)
		if err != nil || ok {
			return err
		}
	}
}

func (b *Bot) loadTriggered(ctx context.Context, msgID string) (raw []byte, msgs []triggeredMessage, err error) {
	raw, err = b.triggeredStore.Get(ctx, msgID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if err := json.Unmarshal(raw, &msgs); err != nil {
		return nil, nil, fmt.Errorf("decode triggered messages: %w", err)
	}
	return raw, msgs, nil
}

// TriggeredMessages 返回处理用户消息 msgID 时发出的消息（范围同 [Ctx.SentMessages]），未开启 [WithTriggeredMessages] 时返回错误。
// 无记录或已过期时返回空切片和 nil。
// 流式消息的 ID 能否用于撤回没有实测过。
func (b *Bot) TriggeredMessages(ctx context.Context, msgID string) ([]api.SentMessage, error) {
	if !b.cfg.triggeredMessages {
		return nil, errors.New("zerino: triggered messages are not recorded without WithTriggeredMessages")
	}
	_, msgs, err := b.loadTriggered(ctx, msgID)
	if err != nil {
		return nil, fmt.Errorf("zerino: read triggered messages: %w", err)
	}
	sent := make([]api.SentMessage, len(msgs))
	for i, m := range msgs {
		sent[i] = api.SentMessage{ID: m.ID, Timestamp: api.Time{Time: m.Timestamp}, MsgIdx: m.MsgIdx}
	}
	return sent, nil
}
