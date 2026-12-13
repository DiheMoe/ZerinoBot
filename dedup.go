package zerino

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/DiheMoe/ZerinoBot/event"
)

// dedupTTL 覆盖 webhook 的整个重放窗口并留出 5 分钟余量：签名时间戳默认允许比本地时间早或晚 10 分钟，
// 同一请求在本地时钟上前后共 20 分钟内都能通过检查，首次收到时可能处在这个范围的任意位置。
const dedupTTL = 25 * time.Minute

type marker struct {
	key   string
	value []byte
}

func dedupID(ev event.Event) string {
	if m, ok := event.MessageOf(ev); ok {
		return m.MsgID
	}
	return ev.ID()
}

func (b *Bot) claim(ctx context.Context, ev event.Event) (m marker, ok bool, err error) {
	id := dedupID(ev)
	if id == "" {
		return marker{}, true, nil
	}
	m = marker{key: id, value: b.markerValue()}
	ok, err = b.dedupStore.SetNX(ctx, m.key, m.value, dedupTTL)
	if err != nil {
		// SetNX 失败时写入可能已在服务端生效，按随机值尝试清理。
		return marker{}, false, errors.Join(fmt.Errorf("zerino: claim event %s: %w", id, err), b.release(ctx, m))
	}
	return m, ok, nil
}

func (b *Bot) markerValue() []byte {
	v := make([]byte, 0, len(b.markerPrefix)+13)
	return strconv.AppendUint(append(v, b.markerPrefix...), b.markerSeq.Add(1), 36)
}

func (b *Bot) release(ctx context.Context, m marker) error {
	if m.key == "" {
		return nil
	}
	ctx, cancel := Detached(ctx)
	defer cancel()
	if _, err := b.dedupStore.CompareAndSwap(ctx, m.key, m.value, nil, 0); err != nil {
		return fmt.Errorf("zerino: release dedup marker: %w", err)
	}
	return nil
}
