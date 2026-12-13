package store

import (
	"context"
	"errors"
	"time"
)

// ErrNotFound 表示 key 不存在或者已经过期。
var ErrNotFound = errors.New("store: not found")

// Store 是带过期时间的键值存储，实现须并发安全且各方法具原子性（多实例共享时跨实例原子）。
// 所有方法的 ttl 小于等于 0 表示永不过期，可用 storetest.Run 验证契约。
// SetNX 和 CompareAndSwap 在结果不确定时须返回错误而非 false。
type Store interface {
	// Get 返回 key 当前的值，不存在或已过期时返回 [ErrNotFound]。
	// 存在的 key 即使值为空（写入时传 nil 也一样）也须返回非 nil 的空切片，以便直接作为 CompareAndSwap 的 oldVal。
	Get(ctx context.Context, key string) ([]byte, error)

	// Set 写入 key 并覆盖原值与过期时间。
	Set(ctx context.Context, key string, val []byte, ttl time.Duration) error

	// SetNX 仅在 key 不存在时写入并返回 true，否则返回 false。
	// 用于事件去重，实现应远快于平台 3 秒 ack 时限。
	SetNX(ctx context.Context, key string, val []byte, ttl time.Duration) (bool, error)

	// CompareAndSwap 在当前值按字节等于 oldVal 时改为 newVal 并设置 ttl，成功返回 true。
	// oldVal 为 nil 要求 key 不存在，newVal 为 nil 表示删除 key（忽略 ttl）。
	CompareAndSwap(ctx context.Context, key string, oldVal, newVal []byte, ttl time.Duration) (bool, error)

	// Delete 删除 key，key 不存在或已过期时返回 nil。
	Delete(ctx context.Context, key string) error
}
