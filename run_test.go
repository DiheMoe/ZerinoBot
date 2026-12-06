package zerino

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestRunStopsTheOtherServesBeforeShuttingDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := newTestBot()
		var order recorder[string]
		b.OnStop(func(context.Context, *Bot) error {
			order.add("stop hook")
			return nil
		})
		boom := errors.New("boom")
		err := b.Run(t.Context(),
			func(context.Context) error { return boom },
			func(ctx context.Context) error {
				<-ctx.Done()
				time.Sleep(time.Second)
				order.add("serve returned")
				return nil
			},
		)
		if !errors.Is(err, boom) {
			t.Errorf("Run = %v, want the error of the serve that returned first", err)
		}
		if got := order.all(); !slices.Equal(got, []string{"serve returned", "stop hook"}) {
			t.Errorf("order = %v, want the other serve to return before the stop hook runs", got)
		}
	})
}

func TestRunInsideRunLeavesTheBotRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := newTestBot()
		err := b.Run(t.Context(), func(ctx context.Context) error {
			inner, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			begin := time.Now()
			if err := b.Run(inner); err != nil {
				return err
			}
			if took := time.Since(begin); took != time.Minute {
				t.Errorf("the inner Run returned after %v, want %v when its ctx ended", took, time.Minute)
			}
			return b.Dispatch(ctx, groupMsg("1", "m1", "hi"))
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil because the inner Run left the bot running", err)
		}
	})
}

func TestRunGraceIncludesTheTimeServesTakeToReturn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, _ := newTestBot()
		var left time.Duration
		b.OnStop(func(ctx context.Context, _ *Bot) error {
			deadline, _ := ctx.Deadline()
			left = time.Until(deadline)
			return nil
		})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		err := b.Run(ctx, func(ctx context.Context) error {
			<-ctx.Done()
			time.Sleep(5 * time.Second)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if want := shutdownTimeout - 5*time.Second; left != want {
			t.Errorf("the stop hook had %v left, want %v", left, want)
		}
	})
}
