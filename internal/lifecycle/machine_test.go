package lifecycle_test

import (
	"context"
	"testing"

	"go.uber.org/goleak"

	"github.com/DiheMoe/ZerinoBot/internal/lifecycle"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func TestBeginOnFreeMachineIgnoresEndedCtx(t *testing.T) {
	// 两个分支同时就绪时 select 随机选，重复多次以暴露问题。
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	m := lifecycle.NewMachine()
	for range 100 {
		turn, err := m.Begin(ctx)
		if err != nil {
			t.Fatalf("Begin on a free Machine with an ended ctx: %v", err)
		}
		turn.End()
	}
}

func TestEndAfterPanicLeavesNoTransientPhase(t *testing.T) {
	m := lifecycle.NewMachine()
	func() {
		defer func() { _ = recover() }()
		turn, err := m.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer turn.End()
		turn.Set(lifecycle.Stopping)
		panic("operation failed")
	}()
	if got := m.State(); got != lifecycle.Stopped {
		t.Errorf("panic while stopping: State() = %d, want %d", got, lifecycle.Stopped)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	turn, err := m.Begin(ended)
	if err != nil {
		t.Fatalf("panic while stopping: next Begin: %v", err)
	}
	turn.End()
}
