package redisstore

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/DiheMoe/ZerinoBot/store"
)

// Store 是基于 Redis 的 [store.Store] 实现，并发安全且跨实例原子。
type Store struct {
	c redis.UniversalClient
}

var _ store.Store = (*Store)(nil)

// New 返回基于 c 的 Store，c 由调用方负责关闭，c 为 nil 时 panic。
// 单次读写超时由 c 的 ReadTimeout 和 WriteTimeout 决定，如需让 ctx 截止时间作用于读写，请开启 c 的 ContextTimeoutEnabled。
func New(c redis.UniversalClient) *Store {
	if c == nil {
		panic("redisstore: nil client")
	}
	return &Store{c: c}
}

// Get 返回 key 当前的值，不存在或已过期时返回 [store.ErrNotFound]。
func (s *Store) Get(ctx context.Context, key string) ([]byte, error) {
	val, err := s.c.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, store.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("redisstore: get: %w", err)
	}
	return val, nil
}

// Set 写入 key 并覆盖原值与过期时间，ttl 小于等于 0 时永不过期。
func (s *Store) Set(ctx context.Context, key string, val []byte, ttl time.Duration) error {
	if err := s.c.Set(ctx, key, val, expiration(ttl)).Err(); err != nil {
		return fmt.Errorf("redisstore: set: %w", err)
	}
	return nil
}

// SetNX 仅在 key 不存在时写入并返回 true，ttl 小于等于 0 时永不过期。
func (s *Store) SetNX(ctx context.Context, key string, val []byte, ttl time.Duration) (bool, error) {
	// 放进 MULTI 事务以禁用 go-redis 读响应失败时的自动重发，防止已写入的 SET NX 重试误返回 false。
	var ok *redis.BoolCmd
	_, err := s.c.TxPipelined(ctx, func(p redis.Pipeliner) error {
		ok = p.SetNX(ctx, key, val, expiration(ttl))
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("redisstore: setnx: %w", err)
	}
	return ok.Val(), nil
}

var casScript = redis.NewScript(`
local cur = redis.call('GET', KEYS[1])
if ARGV[1] == '1' then
	if cur then return 0 end
elseif cur ~= ARGV[2] then
	return 0
end
if ARGV[3] == '1' then
	redis.call('DEL', KEYS[1])
elseif ARGV[5] == '0' then
	redis.call('SET', KEYS[1], ARGV[4])
else
	redis.call('SET', KEYS[1], ARGV[4], 'PX', ARGV[5])
end
return 1
`)

// CompareAndSwap 实现 [store.Store] 的 CompareAndSwap。
func (s *Store) CompareAndSwap(ctx context.Context, key string, oldVal, newVal []byte, ttl time.Duration) (bool, error) {
	ms := expiration(ttl).Milliseconds()
	// 在 MULTI 中直接发 EVAL 避免 EVALSHA 缺脚本无法回退，同时禁用自动重发。
	var swapped *redis.Cmd
	_, err := s.c.TxPipelined(ctx, func(p redis.Pipeliner) error {
		swapped = casScript.Eval(ctx, p, []string{key},
			flag(oldVal == nil), oldVal, flag(newVal == nil), newVal, strconv.FormatInt(ms, 10))
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("redisstore: compare and swap: %w", err)
	}
	n, err := swapped.Int()
	if err != nil {
		return false, fmt.Errorf("redisstore: compare and swap: %w", err)
	}
	return n == 1, nil
}

// Delete 删除 key，不存在或已过期时返回 nil。
func (s *Store) Delete(ctx context.Context, key string) error {
	if err := s.c.Del(ctx, key).Err(); err != nil {
		return fmt.Errorf("redisstore: delete: %w", err)
	}
	return nil
}

// go-redis 将 -1 视为保留原 TTL，且 Redis 按毫秒过期，故正值向上取整至毫秒。
func expiration(ttl time.Duration) time.Duration {
	if ttl <= 0 {
		return 0
	}
	ttl = min(ttl, math.MaxInt64-time.Millisecond)
	return (ttl + time.Millisecond - 1).Truncate(time.Millisecond)
}

func flag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}
