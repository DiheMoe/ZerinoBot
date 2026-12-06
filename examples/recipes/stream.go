package main

import (
	"context"
	"errors"
	"strings"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
)

const streamInterval = 500 * time.Millisecond

// streamAnswer 按 streamInterval 批量发送流式分片，c 取消时用独立 5 秒 ctx 收尾结束流式消息。
func streamAnswer(c *zerino.Ctx, s *zerino.Stream, deltas <-chan string) error {
	ticker := time.NewTicker(streamInterval)
	defer ticker.Stop()
	var pending strings.Builder
	flush := func(ctx context.Context) {
		if pending.Len() == 0 {
			return
		}
		if err := s.Write(ctx, pending.String()); err != nil {
			c.Logger().WarnContext(c, "write stream", "err", err)
		}
		pending.Reset()
	}
	for {
		select {
		case delta, ok := <-deltas:
			if !ok {
				flush(c)
				_, err := s.Finish(c)
				return err
			}
			pending.WriteString(delta)
		case <-ticker.C:
			flush(c)
		case <-c.Done():
			ctx, cancel := context.WithTimeout(context.WithoutCancel(c), 5*time.Second)
			defer cancel()
			flush(ctx)
			_, err := s.Finish(ctx)
			return errors.Join(c.Err(), err)
		}
	}
}

func generate(ctx context.Context, question string) <-chan string {
	deltas := make(chan string)
	go func() {
		defer close(deltas)
		for _, r := range "关于“" + question + "”，我想了想，答案是这样的……" {
			select {
			case <-time.After(50 * time.Millisecond):
			case <-ctx.Done():
				return
			}
			select {
			case deltas <- string(r):
			case <-ctx.Done():
				return
			}
		}
	}()
	return deltas
}
