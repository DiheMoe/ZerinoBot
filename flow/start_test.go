package flow_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/flow"
	"github.com/DiheMoe/ZerinoBot/store"
	"github.com/DiheMoe/ZerinoBot/zerinotest"
)

// 滚动发布时，旧版本实例不认识新版本的 Flow，会把会话当作没有对话，启动时不能覆盖新版本进行中的对话。
func TestStartKeepsAnotherVersionsConversation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := store.NewMemory()
		var trace recorder[string]
		h := zerinotest.New(t, routes(t, flow.NewEngine(), register(&trace), &trace), zerino.WithStore(s))
		other := []byte(`{"name":"newer-version","step":1,"deadline":"2100-01-01T00:00:00Z","data":{}}`)
		if err := s.Set(t.Context(), stateKey(h), other, time.Hour); err != nil {
			t.Fatal(err)
		}
		h.GroupAtMessage("g1", "m1", "注册")
		equal(t, "replies", h.Texts(), nil)
		oneError(t, h, flow.ErrBusy)
		got, err := s.Get(t.Context(), stateKey(h))
		if err != nil || !bytes.Equal(got, other) {
			t.Fatalf("state = %s, %v; want the other version's state %s", got, err, other)
		}
	})
}

// readGate 读完会话状态后等读取次数凑齐 hold 指定的数量再一起返回，模拟两个实例都先读到没有对话、再各自启动。
type readGate struct{ *gateStore }

func (s readGate) Get(ctx context.Context, key string) ([]byte, error) {
	val, err := s.gateStore.Get(ctx, key)
	if strings.Contains(key, ":flow:") {
		s.wait(ctx)
	}
	return val, err
}

func TestConcurrentStartsRunTheFirstStepOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := readGate{&gateStore{Store: store.NewMemory()}}
		var trace recorder[string]
		f := register(&trace)
		h1 := zerinotest.New(t, routes(t, flow.NewEngine(), f, &trace), zerino.WithStore(s))
		h2 := zerinotest.New(t, routes(t, flow.NewEngine(), f, &trace), zerino.WithStore(s))
		s.hold(2)
		h1.Push(atBot("m1", "注册"))
		h2.Push(atBot("m1", "注册"))
		synctest.Wait()
		replies := append(h1.Texts(), h2.Texts()...)
		equal(t, "replies of both instances", replies, []string{"你叫什么？"})
		errs := append(h1.Errors(), h2.Errors()...)
		if len(errs) != 1 || !errors.Is(errs[0], flow.ErrBusy) {
			t.Fatalf("errors = %v, want one ErrBusy from the instance that lost the start", errs)
		}
	})
}
