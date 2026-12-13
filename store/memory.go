package store

import (
	"bytes"
	"context"
	"hash/maphash"
	"sync"
	"time"
	"unsafe"
)

const (
	// 去重标记这类 key 写入后就不会再被读取，只在读取时删除过期 key 的话，它们会一直占着内存，
	// 所以每个分片每写入 sweepEvery 次就随机检查 sweepBatch 个 key。
	sweepBatch = 16
	sweepEvery = 2
	// 按 key 分片加锁，减少多个 goroutine 同时读写时的锁竞争。
	shardCount = 16
)

type memory struct {
	seed   maphash.Seed
	shards [shardCount]memoryShard
}

type memoryShard struct {
	shardState
	_ [cacheLine - unsafe.Sizeof(shardState{})]byte // 填满缓存行，避免相邻分片的锁互相干扰
}

type shardState struct {
	mu     sync.Mutex
	items  map[string]item
	writes uint32
}

const cacheLine = 64

type item struct {
	val     []byte
	expires time.Time
}

// NewMemory 返回一个把数据保存在当前进程内存里的 Store。
// 数据不会在多个实例之间共享，进程退出后也会丢失。
// 返回的 Store 可以被多个 goroutine 同时使用。
func NewMemory() Store {
	m := &memory{seed: maphash.MakeSeed()}
	for i := range m.shards {
		m.shards[i].items = make(map[string]item)
	}
	return m
}

func (m *memory) shard(key string) *memoryShard {
	return &m.shards[maphash.String(m.seed, key)%shardCount]
}

func (m *memory) Get(_ context.Context, key string) ([]byte, error) {
	s := m.shard(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := s.lookupLocked(key, time.Now())
	if !ok {
		return nil, ErrNotFound
	}
	return bytes.Clone(it.val), nil
}

func (m *memory) Set(_ context.Context, key string, val []byte, ttl time.Duration) error {
	s := m.shard(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.items[key] = item{val: clone(val), expires: expiry(now, ttl)}
	s.wroteLocked(now)
	return nil
}

func (m *memory) SetNX(_ context.Context, key string, val []byte, ttl time.Duration) (bool, error) {
	s := m.shard(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if _, ok := s.lookupLocked(key, now); ok {
		return false, nil
	}
	s.items[key] = item{val: clone(val), expires: expiry(now, ttl)}
	s.wroteLocked(now)
	return true, nil
}

func (m *memory) CompareAndSwap(_ context.Context, key string, oldVal, newVal []byte, ttl time.Duration) (bool, error) {
	s := m.shard(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	it, ok := s.lookupLocked(key, now)
	if oldVal == nil {
		if ok {
			return false, nil
		}
	} else if !ok || !bytes.Equal(it.val, oldVal) {
		return false, nil
	}
	if newVal == nil {
		delete(s.items, key)
		return true, nil
	}
	s.items[key] = item{val: clone(newVal), expires: expiry(now, ttl)}
	s.wroteLocked(now)
	return true, nil
}

func (m *memory) Delete(_ context.Context, key string) error {
	s := m.shard(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.items, key)
	return nil
}

func (s *memoryShard) lookupLocked(key string, now time.Time) (item, bool) {
	it, ok := s.items[key]
	if !ok {
		return item{}, false
	}
	if !it.expires.IsZero() && !now.Before(it.expires) {
		delete(s.items, key)
		return item{}, false
	}
	return it, true
}

func (s *memoryShard) wroteLocked(now time.Time) {
	s.writes++
	if s.writes%sweepEvery == 0 {
		s.sweepLocked(now)
	}
}

// map 的遍历起点是随机的，所以多次写入之后，过期的 key 都会被检查到。
func (s *memoryShard) sweepLocked(now time.Time) {
	checked := 0
	for key, it := range s.items {
		if checked == sweepBatch {
			return
		}
		checked++
		if !it.expires.IsZero() && !now.Before(it.expires) {
			delete(s.items, key)
		}
	}
}

// clone 复制 val，nil 也存成非 nil 的空切片，使 Get 读出的值与 Redis 一样不为 nil。
func clone(val []byte) []byte { return append([]byte{}, val...) }

func expiry(now time.Time, ttl time.Duration) time.Time {
	if ttl <= 0 {
		return time.Time{}
	}
	return now.Add(ttl)
}
