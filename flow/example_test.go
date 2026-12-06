package flow_test

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/flow"
	"github.com/DiheMoe/ZerinoBot/store"
)

// 两步注册对话：先问名字再问年龄，支持输入重试和“取消”退出。
func Example() {
	type Register struct {
		Name string
		Age  int
	}
	register := flow.New[Register]("register",
		flow.WithIdleTimeout(2*time.Minute), flow.WithMaxRetriesPerStep(3), flow.WithCancelOn("取消")).
		Step(func(c *zerino.Ctx, s *Register) (flow.Action, error) {
			return flow.Next, c.Reply("你叫什么？")
		}).
		Step(func(c *zerino.Ctx, s *Register) (flow.Action, error) {
			s.Name = c.Text()
			return flow.Next, c.Reply("几岁？")
		}).
		Step(func(c *zerino.Ctx, s *Register) (flow.Action, error) {
			age, err := strconv.Atoi(c.Text())
			if err != nil {
				return flow.Retry, c.Reply("请输入数字")
			}
			s.Age = age
			return flow.End, c.Reply(fmt.Sprintf("%s，%d 岁，注册成功", s.Name, age))
		}).
		OnExit(func(c *zerino.Ctx, s *Register, r flow.ExitReason) error {
			if r == flow.ExitIdleTimeout {
				return c.Reply("上一个对话已超时，请重新开始")
			}
			return nil
		})

	// 多实例部署时替换为共享 Store，例如 redisstore。
	s := store.NewMemory()
	bot := zerino.New("app-id", "app-secret", zerino.WithStore(s))
	flows := flow.NewEngine()
	bot.OnCommand("注册").Handle(flow.StartHandler(flows, register))
	if err := bot.Install(context.Background(), flows.Plugin()); err != nil {
		log.Fatal(err)
	}
}
