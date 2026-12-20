package zerino

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/DiheMoe/ZerinoBot/store"
)

const (
	// seqTTL 要长过被动回复的窗口，窗口的实测见 [Bot.ReserveSeqs]。
	seqTTL = 2 * time.Hour
	// 官方文档写一条消息最多被动回复 5 次，所以 Ctx 一次预留 5 个，一个事件通常只需预留一次。
	ctxSeqBlock = 5
)

// ReserveSeqs 为 msgID 指向的用户消息预留 n 个连续的 msg_seq，返回第一个，预留的是 first 到 first+n-1。
// 用于先给几条回复编好序号再发，例如记下每一条回复的序号，换一个副本补发时沿用，平台会丢弃已经送达的那几条。
//
// 框架在 Store 里给每条消息记一个计数，[Ctx] 的回复、[Bot.ReplyMessage] 的 seq 传 0 时和这里都从它取号，多个副本共用 Store 时也不会重复。
// 取号时 Store 出错返回包装了它的错误，从计数取号的回复这时不发送。
// 计数在最后一次取号两小时以后过期，之后同一条消息又从 1 取号。
// 实测群消息 61 分钟后已经不能被动回复。
// 单聊的回复窗口没有测出上限，它如果超过两小时，计数过期以后的回复会和用过的序号重复。
//
// msgID 为空返回 [ErrNotReplyable]，n 小于 1 返回错误。
func (b *Bot) ReserveSeqs(ctx context.Context, msgID string, n int) (first int64, err error) {
	if msgID == "" {
		return 0, ErrNotReplyable
	}
	if n < 1 {
		return 0, fmt.Errorf("zerino: reserve msg_seq: n %d is not positive", n)
	}
	return b.reserveSeqs(ctx, passiveRef{msgID: msgID}, int64(n))
}

// reserveSeqs 把 ref 的计数加 n，返回预留的第一个序号。
func (b *Bot) reserveSeqs(ctx context.Context, ref passiveRef, n int64) (int64, error) {
	key := "e:" + ref.eventID
	if ref.msgID != "" {
		key = "m:" + ref.msgID
	}
	for {
		old, err := b.seqStore.Get(ctx, key)
		var last int64
		switch {
		case errors.Is(err, store.ErrNotFound):
			old = nil
		case err != nil:
			return 0, fmt.Errorf("zerino: reserve msg_seq: %w", err)
		default:
			if last, err = strconv.ParseInt(string(old), 10, 64); err != nil || last < 0 || last > math.MaxInt64-n {
				return 0, fmt.Errorf("zerino: reserve msg_seq: bad counter %q for %s", old, key)
			}
		}
		ok, err := b.seqStore.CompareAndSwap(ctx, key, old, strconv.AppendInt(nil, last+n, 10), seqTTL)
		if err != nil {
			return 0, fmt.Errorf("zerino: reserve msg_seq: %w", err)
		}
		if ok {
			return last + 1, nil
		}
		if err := ctx.Err(); err != nil {
			return 0, fmt.Errorf("zerino: reserve msg_seq: %w", err)
		}
	}
}

// nextSeq 从 Ctx 预留的序号里取下一个，用完时再预留一段。
func (c *Ctx) nextSeq(ref passiveRef) (int64, error) {
	s := c.eventState
	s.seqMu.Lock()
	defer s.seqMu.Unlock()
	if s.seqNext == s.seqEnd {
		first, err := c.bot.reserveSeqs(c, ref, ctxSeqBlock)
		if err != nil {
			return 0, err
		}
		s.seqNext, s.seqEnd = first, first+ctxSeqBlock
	}
	s.seqNext++
	return s.seqNext - 1, nil
}
