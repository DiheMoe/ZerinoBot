package store

import (
	"context"
	"time"
)

// WithPrefix 返回为所有 key 自动加上 prefix 前缀的 [Store] 视图，并发安全性同 s。
// prefix 为空时直接返回 s，s 为 nil 时 panic，共用同一 Store 的视图前缀不能互为前缀。
func WithPrefix(s Store, prefix string) Store {
	if s == nil {
		panic("store: nil Store")
	}
	if prefix == "" {
		return s
	}
	return &prefixView{base: s, prefix: prefix}
}

type prefixView struct {
	base   Store
	prefix string
}

func (v *prefixView) Get(ctx context.Context, key string) ([]byte, error) {
	return v.base.Get(ctx, v.prefix+key)
}

func (v *prefixView) Set(ctx context.Context, key string, val []byte, ttl time.Duration) error {
	return v.base.Set(ctx, v.prefix+key, val, ttl)
}

func (v *prefixView) SetNX(ctx context.Context, key string, val []byte, ttl time.Duration) (bool, error) {
	return v.base.SetNX(ctx, v.prefix+key, val, ttl)
}

func (v *prefixView) CompareAndSwap(ctx context.Context, key string, oldVal, newVal []byte, ttl time.Duration) (bool, error) {
	return v.base.CompareAndSwap(ctx, v.prefix+key, oldVal, newVal, ttl)
}

func (v *prefixView) Delete(ctx context.Context, key string) error {
	return v.base.Delete(ctx, v.prefix+key)
}
