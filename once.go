package zerino

import (
	"context"
	"fmt"
	"strconv"
	"time"
)

// ClaimOnce 认领周期为 every 的定时任务 job 在 tick 所属时间窗（按 UTC 零点对齐）的执行权。
// 共享同一 Store 的实例中，同一 Bot 下同一时间窗最多一次调用返回 true，实例间时钟误差应小于 every。
// 认领后若实例崩溃，本次任务不会补发，job 为空或 every 小于 1 秒时 panic。
func (b *Bot) ClaimOnce(ctx context.Context, job string, tick time.Time, every time.Duration) (bool, error) {
	if job == "" {
		panic("zerino: empty job")
	}
	if every < time.Second {
		panic("zerino: claim interval must be at least one second")
	}
	key := job + ":" + strconv.FormatInt(tick.Truncate(every).Unix(), 10)
	ok, err := b.onceStore.SetNX(ctx, key, []byte("1"), 2*every)
	if err != nil {
		return false, fmt.Errorf("zerino: claim %s: %w", job, err)
	}
	return ok, nil
}
