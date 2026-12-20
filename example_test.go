package zerino_test

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/gateway"
	"github.com/DiheMoe/ZerinoBot/message"
	"github.com/DiheMoe/ZerinoBot/rule"
	"github.com/DiheMoe/ZerinoBot/webhook"
)

func Example() {
	bot := zerino.New("app-id", "app-secret")
	bot.OnCommand("ping").Handle(func(c *zerino.Ctx) error {
		return c.Reply("pong")
	})
	zerino.On[*event.GroupAddRobot](bot).Handle(func(c *zerino.Ctx, e *event.GroupAddRobot) error {
		return c.Reply("大家好")
	})
	mux := http.NewServeMux()
	mux.Handle("POST /callback", webhook.NewHandler(bot))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := bot.ListenAndServe(ctx, ":8080", mux); err != nil {
		log.Fatal(err)
	}
}

// 单进程运行多个机器人，共用一个回调地址。
func ExampleManager() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	commands := zerino.NewPlugin("commands")
	commands.OnCommand("ping").Handle(func(c *zerino.Ctx) error {
		return c.Reply("pong")
	})
	m := zerino.NewManager()
	for appID, secret := range map[string]string{"app-id-1": "secret-1", "app-id-2": "secret-2"} {
		bot := zerino.New(appID, secret)
		if err := bot.Install(ctx, commands); err != nil {
			log.Fatal(err)
		}
		if err := m.Register(ctx, bot); err != nil {
			log.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	mux.Handle("POST /callback", webhook.NewMultiHandler(m.Bot))
	if err := m.ListenAndServe(ctx, ":8080", mux); err != nil {
		log.Fatal(err)
	}
}

// 用规则、Continue 和优先级组合插件路由。
func ExamplePlugin() {
	var weatherTalks atomic.Int64
	p := zerino.NewPlugin("日常")
	p.OnCommand("签到").Rules(rule.OnlyGroup).Handle(func(c *zerino.Ctx) error {
		return c.Reply("签到成功")
	})
	p.OnKeyword("天气").Continue().Handle(func(*zerino.Ctx) error {
		weatherTalks.Add(1)
		return nil
	})
	p.OnCommand("天气", "weather").Handle(func(c *zerino.Ctx) error {
		return c.Reply(c.Route().Args + "今天晴")
	})
	p.OnMessage().Rules(rule.OnlyToMe).Priority(100).Handle(func(c *zerino.Ctx) error {
		return c.Reply("没听懂")
	})
	bot := zerino.New("app-id", "app-secret")
	if err := bot.Install(context.Background(), p); err != nil {
		log.Fatal(err)
	}
}

// 用 ParseArgs 解析命令选项并用 MentionedMembers 读取被 @ 成员。
func ExampleCtx_ParseArgs() {
	bot := zerino.New("app-id", "app-secret")
	bot.OnCommand("禁言").Rules(rule.OnlyGroupAdmin).Handle(func(c *zerino.Ctx) error {
		args := struct {
			Minutes int `flag:"minutes" usage:"禁言的分钟数"`
		}{Minutes: 10}
		if err := c.ParseArgs(&args); err != nil {
			return c.Reply(err.Error())
		}
		expireAt := time.Now().Add(time.Duration(args.Minutes) * time.Minute)
		var changes []api.MemberMuteChange
		for _, m := range c.MentionedMembers() {
			changes = append(changes, api.MemberMuteChange{Op: api.MuteAdd, MemberOpenID: m.MemberOpenID, ExpireAt: expireAt})
		}
		if len(changes) == 0 {
			return c.Reply("请 @ 要禁言的成员")
		}
		return c.API().SetGroupMemberMute(c, c.Origin().GroupOpenID, changes)
	})
}

// 在插件后台任务里用 ClaimOnce 做多实例定时提醒。
func ExamplePlugin_Background() {
	const groupOpenID = "group-openid"
	remind := zerino.NewPlugin("休息提醒")
	remind.Background(func(ctx context.Context, b *zerino.Bot) {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				ok, err := b.ClaimOnce(ctx, "remind", now, time.Hour)
				if err != nil {
					b.Logger().ErrorContext(ctx, "claim reminder", "appid", b.AppID(), "err", err)
				}
				if !ok {
					continue
				}
				to := event.Chat{GroupOpenID: groupOpenID}
				if _, err := b.SendProactive(ctx, to, message.Text("坐了一个小时了，起来活动一下吧")); err != nil {
					b.Logger().ErrorContext(ctx, "send reminder", "appid", b.AppID(), "err", err)
				}
			}
		}
	})
	bot := zerino.New("app-id", "app-secret")
	if err := bot.Install(context.Background(), remind); err != nil {
		log.Fatal(err)
	}
}

// 用插件路由级中间件在执行管理命令前检查权限。
func ExamplePlugin_UseRoute() {
	admin := zerino.NewPlugin("管理")
	admin.UseRoute(func(next zerino.Handler) zerino.Handler {
		return func(c *zerino.Ctx) error {
			if !rule.OnlyGroupAdmin(c) {
				return c.Reply("没有权限")
			}
			return next(c)
		}
	})
	admin.OnCommand("重载").Handle(func(c *zerino.Ctx) error {
		return c.Reply("配置已重新加载")
	})
	bot := zerino.New("app-id", "app-secret")
	if err := bot.Install(context.Background(), admin); err != nil {
		log.Fatal(err)
	}
}

// 插件注册自定义 HTTP 接口，由应用在 HTTPHandler 外加 token 校验。
func ExamplePlugin_HandleHTTP() {
	const groupOpenID = "group-openid"
	deploy := zerino.NewPlugin("部署通知")
	deploy.HandleHTTP("POST /webhooks/deploy", func(b *zerino.Bot) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			to := event.Chat{GroupOpenID: groupOpenID}
			if _, err := b.SendProactive(r.Context(), to, message.Text("部署完成："+r.FormValue("version"))); err != nil {
				http.Error(w, "send failed", http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	})
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	bot := zerino.New("app-id", "app-secret")
	if err := bot.Install(ctx, deploy); err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("POST /callback", webhook.NewHandler(bot))
	mux.Handle("/", requireToken(os.Getenv("API_TOKEN"), bot.HTTPHandler()))
	if err := bot.ListenAndServe(ctx, ":8080", mux); err != nil {
		log.Fatal(err)
	}
}

// 多机器人进程按路径里的 AppID 把自定义 HTTP 请求分给对应机器人。
func ExampleBot_HTTPHandler() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	m := zerino.NewManager()
	mux := http.NewServeMux()
	mux.Handle("POST /callback", webhook.NewMultiHandler(m.Bot))
	mux.Handle("/bots/{appid}/", requireToken(os.Getenv("API_TOKEN"), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		appID := r.PathValue("appid")
		bot, ok := m.Bot(appID)
		if !ok {
			http.NotFound(w, r)
			return
		}
		// 以斜杠结尾的路径，ServeMux 补斜杠重定向会丢失前缀。
		http.StripPrefix("/bots/"+appID, bot.HTTPHandler()).ServeHTTP(w, r)
	})))
	if err := m.ListenAndServe(ctx, ":8080", mux); err != nil {
		log.Fatal(err)
	}
}

// 用 Run 同时管理 WebSocket 网关和插件 HTTP 服务。
func ExampleBot_Run() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	bot := zerino.New("app-id", "app-secret")
	err := bot.Run(ctx,
		func(ctx context.Context) error { return gateway.Run(ctx, bot) },
		func(ctx context.Context) error {
			return bot.ListenAndServe(ctx, ":8080", requireToken(os.Getenv("API_TOKEN"), bot.HTTPHandler()))
		},
	)
	if err != nil {
		log.Fatal(err)
	}
}

// 多机器人 WebSocket 进程用 Run 管理所有网关，单个失败时记录日志而不停掉其余机器人。
func ExampleManager_Run() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	m := zerino.NewManager()
	var serve []func(context.Context) error
	for appID, secret := range map[string]string{"app-id-1": "secret-1", "app-id-2": "secret-2"} {
		bot := zerino.New(appID, secret)
		if err := m.Register(ctx, bot); err != nil {
			log.Fatal(err)
		}
		serve = append(serve, func(ctx context.Context) error {
			if err := gateway.Run(ctx, bot); err != nil {
				bot.Logger().ErrorContext(ctx, "run gateway", "appid", bot.AppID(), "err", err)
			}
			<-ctx.Done()
			return nil
		})
	}
	if err := m.Run(ctx, serve...); err != nil {
		log.Fatal(err)
	}
}

func requireToken(token string, next http.Handler) http.Handler {
	if token == "" {
		panic("requireToken: empty token")
	}
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type traceIDKey struct{}

// 用事件级中间件把追踪 ID 放进 context，供后续 handler 和 OpenAPI 请求使用。
func ExampleCtx_WithContext() {
	bot := zerino.New("app-id", "app-secret")
	bot.Use(func(next zerino.Handler) zerino.Handler {
		return func(c *zerino.Ctx) error {
			return next(c.WithContext(context.WithValue(c, traceIDKey{}, rand.Text())))
		}
	})
	bot.OnCommand("trace").Handle(func(c *zerino.Ctx) error {
		id, _ := c.Value(traceIDKey{}).(string)
		return c.Reply("追踪 ID 是 " + id)
	})
}

// 用 WithSessionKeyFunc 把同一个群的事件划进同一会话，支持全群抢答。
func ExampleWithSessionKeyFunc() {
	bot := zerino.New("app-id", "app-secret", zerino.WithSessionKeyFunc(func(ev event.Event, def string) string {
		if o, ok := event.OriginOf(ev); ok && o.GroupOpenID != "" {
			return "g:" + o.GroupOpenID
		}
		return def
	}))
	bot.OnCommand("抢答").Handle(func(c *zerino.Ctx) error {
		return c.Reply("这道题属于会话 " + c.SessionKey())
	})
}

// 用分片上传回复本地视频，配合 NoTimeout 避开默认处理时限。
func ExampleCtx_ReplyMessage() {
	bot := zerino.New("app-id", "app-secret")
	bot.OnCommand("intro").NoTimeout().Handle(func(c *zerino.Ctx) error {
		f, err := os.Open("intro.mp4")
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		_, err = c.ReplyMessage(message.MediaReader(message.KindVideo, info.Name(), f, info.Size()))
		return err
	})
}

// 回复带签到按钮的 Markdown 消息并处理按钮点击。
func ExampleCtx_ReplyMessage_keyboard() {
	bot := zerino.New("app-id", "app-secret")
	bot.OnCommand("菜单").Handle(func(c *zerino.Ctx) error {
		m := message.Markdown("## 每日签到").WithKeyboard(&message.Keyboard{
			Rows: []message.Row{{Buttons: []message.Button{message.CallbackButton("签到", "checkin")}}},
		})
		_, err := c.ReplyMessage(m)
		return err
	})
	zerino.On[*event.Interaction](bot).Handle(func(c *zerino.Ctx, e *event.Interaction) error {
		if e.Data.Resolved.ButtonData != "checkin" {
			return nil
		}
		return c.Reply("签到成功")
	})
}

// 在单聊里用流式消息分段回复。
func ExampleCtx_Stream() {
	bot := zerino.New("app-id", "app-secret")
	zerino.On[*event.C2CMessage](bot).Handle(func(c *zerino.Ctx, _ *event.C2CMessage) error {
		s, err := c.Stream(api.StreamMarkdown)
		if err != nil {
			return err
		}
		for _, delta := range []string{"今天", "天气", "不错。"} { // 例如大模型逐段生成的回答
			if err := s.Write(c, delta); err != nil {
				return err
			}
		}
		_, err = s.Finish(c)
		return err
	})
}

// 处理函数先回一句，得出回答以后在事件之外被动回复同一条消息。
func ExampleBot_ReplyMessage() {
	bot := zerino.New("app-id", "app-secret")
	bot.OnCommand("问").Handle(func(c *zerino.Ctx) error {
		msg, _ := event.MessageOf(c.Event())
		chat, msgID, question := c.Origin().Chat, msg.MsgID, c.Route().Args
		go func() {
			answer := "关于" + question + "的回答" // 例如等 Agent 想好以后的回答
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			// seq 传 0 从这条消息的计数取号，不会和 Ctx 的回复或别的副本发的回复重复。
			if _, err := bot.ReplyMessage(ctx, chat, msgID, 0, message.Text(answer)); err != nil {
				bot.Logger().ErrorContext(ctx, "reply later", "err", err)
			}
		}()
		return c.Reply("让我想想……")
	})
}

// 允许命令名后面直接接参数，并用 NoSpace 区分两种写法。
func ExampleMatcher_AllowNoSpace() {
	bot := zerino.New("app-id", "app-secret")
	bot.OnCommand("汇率").AllowNoSpace().Handle(func(c *zerino.Ctx) error {
		r := c.Route() // “汇率100美元”和“汇率 100美元”的 Args 都是“100美元”
		currency := strings.TrimLeft(r.Args, "0123456789.")
		amount := r.Args[:len(r.Args)-len(currency)]
		if amount == "" {
			if r.NoSpace {
				// 直接接着的不是金额，例如“汇率怎么算”，多半不是在用这个命令，交给后面的路由。
				return zerino.SkipRoute
			}
			return c.Reply("用法：汇率 100美元")
		}
		return c.Reply(amount + currency + "约合……")
	})
	bot.OnMessage().Rules(rule.OnlyToMe).Priority(100).Handle(func(c *zerino.Ctx) error {
		return c.Reply("交给 Agent 回答")
	})
}
