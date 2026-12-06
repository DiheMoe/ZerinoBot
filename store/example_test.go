package store_test

import (
	"context"
	"fmt"
	"time"

	"github.com/DiheMoe/ZerinoBot/store"
)

// 用 SetNX 去重，只有第一次写入成功。
func ExampleNewMemory() {
	s := store.NewMemory()
	ctx := context.Background()
	for range 2 {
		ok, err := s.SetNX(ctx, "event:1", []byte("claimed"), time.Minute)
		if err != nil {
			panic(err)
		}
		fmt.Println(ok)
	}
	// Output:
	// true
	// false
}

// 用 WithPrefix 隔离共用同一个 Store 的不同功能。
func ExampleWithPrefix() {
	s := store.NewMemory()
	ctx := context.Background()
	checkin := store.WithPrefix(s, "checkin:")
	quiz := store.WithPrefix(s, "quiz:")
	if err := checkin.Set(ctx, "alice", []byte("3 days"), 0); err != nil {
		panic(err)
	}
	if err := quiz.Set(ctx, "alice", []byte("42 points"), 0); err != nil {
		panic(err)
	}
	val, err := checkin.Get(ctx, "alice")
	if err != nil {
		panic(err)
	}
	fmt.Println(string(val))
	val, err = s.Get(ctx, "quiz:alice")
	if err != nil {
		panic(err)
	}
	fmt.Println(string(val))
	// Output:
	// 3 days
	// 42 points
}
