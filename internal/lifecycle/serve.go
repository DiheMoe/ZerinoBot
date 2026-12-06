package lifecycle

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Serve 并发运行所有 serve 直到 ctx 结束或任一 serve 返回，取消其余 serve 并等待全部退出，返回合并错误。
func Serve(ctx context.Context, serve []func(ctx context.Context) error) error {
	_, err := serveAll(ctx, serve)
	return err
}

// ServeThenStop 先执行 [Serve]，随后以开始收尾时刻起算 grace 宽限期调用 stop，合并返回错误。
func ServeThenStop(ctx context.Context, grace time.Duration, serve []func(ctx context.Context) error, stop func(ctx context.Context) error) error {
	stopping, err := serveAll(ctx, serve)
	stopCtx, cancel := context.WithDeadline(context.WithoutCancel(ctx), stopping.Add(grace))
	defer cancel()
	return errors.Join(err, stop(stopCtx))
}

// serveAll 与 [Serve] 相同，另外返回开始收尾的时刻。
func serveAll(ctx context.Context, serve []func(ctx context.Context) error) (stopping time.Time, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make([]error, len(serve))
	var wg sync.WaitGroup
	for i, f := range serve {
		wg.Go(func() {
			defer cancel()
			errs[i] = f(ctx)
		})
	}
	<-ctx.Done()
	stopping = time.Now()
	wg.Wait()
	return stopping, errors.Join(errs...)
}
