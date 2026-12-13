package store

import (
	"strconv"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"
)

func TestMemorySweepsExpiredKeysOnWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewMemory().(*memory)
		ctx := t.Context()
		for i := range 1000 {
			if err := m.Set(ctx, "old"+strconv.Itoa(i), []byte("v"), time.Second); err != nil {
				t.Fatal(err)
			}
		}
		time.Sleep(2 * time.Second)
		for i := range 1000 {
			if err := m.Set(ctx, "new"+strconv.Itoa(i), []byte("v"), 0); err != nil {
				t.Fatal(err)
			}
		}
		n := 0
		for i := range m.shards {
			n += len(m.shards[i].items)
		}
		if n > 1100 {
			t.Fatalf("%d keys left after writes, want most of the 1000 expired keys removed", n)
		}
	})
}

func TestMemoryShardFillsACacheLine(t *testing.T) {
	if size := unsafe.Sizeof(memoryShard{}); size != cacheLine {
		t.Fatalf("memoryShard is %d bytes, want %d", size, cacheLine)
	}
}
