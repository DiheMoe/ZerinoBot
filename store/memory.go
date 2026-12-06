package store

import (
	"bytes"
	"context"
	"sync"
	"time"
)

// 去重标记这类 key 写入后就不会再被读取，只在读取时删除过期 key 的话，它们会一直占着内存。
const sweepBatch = 16

type memory struct {
	mu    sync.Mutex
	items map[string]item
}

type item struct {
	val     []byte
	expires time.Time
}

// NewMemory 返回一个把数据保存在当前进程内存里的 Store。
// 数据不会在多个实例之间共享，进程退出后也会丢失。
// 返回的 Store 可以被多个 goroutine 同时使用。
func NewMemory() Store {
	return &memory{items: make(map[string]item)}
}

func (m *memory) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.lookupLocked(key, time.Now())
	if !ok {
		return nil, ErrNotFound
	}
	return bytes.Clone(it.val), nil
}

func (m *memory) Set(_ context.Context, key string, val []byte, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.items[key] = item{val: bytes.Clone(val), expires: expiry(now, ttl)}
	m.sweepLocked(now)
	return nil
}

func (m *memory) SetNX(_ context.Context, key string, val []byte, ttl time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if _, ok := m.lookupLocked(key, now); ok {
		return false, nil
	}
	m.items[key] = item{val: bytes.Clone(val), expires: expiry(now, ttl)}
	m.sweepLocked(now)
	return true, nil
}

func (m *memory) CompareAndSwap(_ context.Context, key string, oldVal, newVal []byte, ttl time.Duration) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	it, ok := m.lookupLocked(key, now)
	if oldVal == nil {
		if ok {
			return false, nil
		}
	} else if !ok || !bytes.Equal(it.val, oldVal) {
		return false, nil
	}
	if newVal == nil {
		delete(m.items, key)
		return true, nil
	}
	m.items[key] = item{val: bytes.Clone(newVal), expires: expiry(now, ttl)}
	m.sweepLocked(now)
	return true, nil
}

func (m *memory) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, key)
	return nil
}

func (m *memory) lookupLocked(key string, now time.Time) (item, bool) {
	it, ok := m.items[key]
	if !ok {
		return item{}, false
	}
	if !it.expires.IsZero() && !now.Before(it.expires) {
		delete(m.items, key)
		return item{}, false
	}
	return it, true
}

// map 的遍历起点是随机的，所以多次写入之后，过期的 key 都会被检查到。
func (m *memory) sweepLocked(now time.Time) {
	checked := 0
	for key, it := range m.items {
		if checked == sweepBatch {
			return
		}
		checked++
		if !it.expires.IsZero() && !now.Before(it.expires) {
			delete(m.items, key)
		}
	}
}

func expiry(now time.Time, ttl time.Duration) time.Time {
	if ttl <= 0 {
		return time.Time{}
	}
	return now.Add(ttl)
}
