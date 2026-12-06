package lifecycle_test

import (
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/DiheMoe/ZerinoBot/internal/lifecycle"
)

func TestGateWaitNeverReturnsWhileACallIsInside(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const callers = 8
		for range 200 {
			g := lifecycle.NewGate()
			var inside, late atomic.Int32
			var waited atomic.Bool
			var ready, wg sync.WaitGroup
			ready.Add(callers)
			for range callers {
				wg.Go(func() {
					for i := 0; i < 1000 && g.Enter(); i++ {
						inside.Add(1)
						if waited.Load() {
							late.Add(1)
						}
						runtime.Gosched()
						inside.Add(-1)
						g.Leave()
						if i == 0 {
							ready.Done()
						}
					}
				})
			}
			ready.Wait()
			if err := g.Wait(t.Context()); err != nil {
				t.Fatal(err)
			}
			waited.Store(true)
			n := inside.Load()
			wg.Wait()
			if n != 0 {
				t.Fatalf("Wait returned while %d calls were inside", n)
			}
			if n := late.Load(); n != 0 {
				t.Fatalf("%d calls ran after Wait returned", n)
			}
		}
	})
}
