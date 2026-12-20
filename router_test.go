package zerino

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DiheMoe/ZerinoBot/event"
)

func groupEvent(text string) *event.GroupAtMessage {
	return &event.GroupAtMessage{
		Meta: event.Meta{EventID: "GROUP_AT_MESSAGE_CREATE:1"},
		Message: event.Message{
			MsgID:     "msg-1",
			Author:    event.Author{MemberOpenID: "m1"},
			Content:   text,
			Timestamp: event.Time{Time: time.Now()},
		},
		GroupOpenID: "g1",
	}
}

func c2cEvent(text string) *event.C2CMessage {
	return &event.C2CMessage{
		Meta:    event.Meta{EventID: "C2C_MESSAGE_CREATE:1"},
		Message: event.Message{MsgID: "msg-1", Author: event.Author{UserOpenID: "u1"}, Content: text},
	}
}

func newCtx(t *testing.T, b *Bot, ev event.Event) *Ctx {
	origin, hasOrigin := event.OriginOf(ev)
	s := &eventState{bot: b, ev: ev, origin: origin, hasOrigin: hasOrigin, session: b.sessionOf(ev, origin, hasOrigin)}
	return &Ctx{ctx: t.Context(), eventState: s}
}

func handle(t *testing.T, b *Bot, ev event.Event) (*Ctx, error) {
	t.Helper()
	c := newCtx(t, b, ev)
	h, err := b.compose()
	if err != nil {
		t.Fatal(err)
	}
	return c, h(c)
}

func groupMessage(text string, toMe bool) *event.GroupMessage {
	m := &event.GroupMessage{
		Meta:        event.Meta{EventID: "GROUP_MESSAGE_CREATE:1"},
		Message:     event.Message{MsgID: "msg-1", Author: event.Author{MemberOpenID: "m1"}, Content: text},
		GroupOpenID: "g1",
	}
	if toMe {
		m.Content = "<@BOT1> " + text
		m.Mentions = []event.Mention{{ID: "BOT1", MemberOpenID: "BOT1", Bot: true, IsYou: true, Scope: "single"}}
	}
	return m
}

func TestMatchers(t *testing.T) {
	notice := &event.GroupAddRobot{GroupNotice: event.GroupNotice{GroupOpenID: "g9"}}
	ping := func(p *Plugin) *Matcher { return p.OnCommand("ping") }
	tests := []struct {
		name     string
		register func(p *Plugin) *Matcher
		ev       event.Event
		want     *Route // nil 表示不命中，Plugin 不用填
	}{
		{"command", ping, groupEvent("ping"), &Route{Kind: RouteCommand, Patterns: []string{"ping"}, Matched: "ping"}},
		{"command with a slash and args", ping, groupEvent(" /ping  a b "),
			&Route{Kind: RouteCommand, Patterns: []string{"ping"}, Matched: "ping", Args: "a b"}},
		{"command followed by a letter", ping, groupEvent("pingx"), nil},
		{"rule reading the route", func(p *Plugin) *Matcher {
			return p.OnCommand("ping").Rules(func(c *Ctx) bool { return c.Route().Matched == "ping" })
		}, groupEvent("ping"), &Route{Kind: RouteCommand, Patterns: []string{"ping"}, Matched: "ping"}},
		{"rule failing", func(p *Plugin) *Matcher { return p.OnCommand("ping").Rules(toMe, inC2C) }, groupEvent("ping"), nil},
		{"second name of a command", func(p *Plugin) *Matcher { return p.OnCommand("天气", "weather") }, groupEvent("weather 北京"),
			&Route{Kind: RouteCommand, Patterns: []string{"天气", "weather"}, Matched: "weather", Args: "北京"}},
		{"regex", func(p *Plugin) *Matcher { return p.OnRegex(`^(早|晚)安$`) }, groupEvent("晚安"),
			&Route{Kind: RouteRegex, Patterns: []string{`^(早|晚)安$`}, Submatches: []string{"晚安", "晚"}}},
		{"regex on a notice", func(p *Plugin) *Matcher { return p.OnRegex(`^$`) }, notice, nil},
		{"prefix", func(p *Plugin) *Matcher { return p.OnPrefix("翻译", "tr") }, groupEvent("tr  hello"),
			&Route{Kind: RoutePrefix, Patterns: []string{"翻译", "tr"}, Matched: "tr", Args: "hello"}},
		{"suffix", func(p *Plugin) *Matcher { return p.OnSuffix("是什么") }, groupEvent("猫 是什么"),
			&Route{Kind: RouteSuffix, Patterns: []string{"是什么"}, Matched: "是什么", Args: "猫"}},
		{"keyword", func(p *Plugin) *Matcher { return p.OnKeyword("早", "晚") }, groupEvent("大家晚上好"),
			&Route{Kind: RouteKeyword, Patterns: []string{"早", "晚"}, Matched: "晚"}},
		{"full match", func(p *Plugin) *Matcher { return p.OnFullMatch("早安", "晚安") }, groupEvent(" 晚安 "),
			&Route{Kind: RouteFullMatch, Patterns: []string{"早安", "晚安"}, Matched: "晚安"}},
		{"message", func(p *Plugin) *Matcher { return p.OnMessage() }, c2cEvent("hi"), &Route{Kind: RouteMessage}},
		{"message on a notice", func(p *Plugin) *Matcher { return p.OnMessage() }, notice, nil},
		{"event type", func(p *Plugin) *Matcher { return On[*event.GroupAddRobot](p).m }, notice,
			&Route{Kind: RouteEvent, Patterns: []string{"*event.GroupAddRobot"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, _ := newTestBot()
			p := NewPlugin("p")
			var got *Route
			tt.register(p).Handle(func(c *Ctx) error {
				r := c.Route()
				got = &r
				return nil
			})
			install(t, b, p)
			if _, err := handle(t, b, tt.ev); err != nil {
				t.Fatal(err)
			}
			if tt.want != nil {
				tt.want.Plugin = "p"
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Route() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// package zerino 测试无法导入 rule 包。
func toMe(c *Ctx) bool    { return c.IsToMe() }
func inGroup(c *Ctx) bool { return c.Origin().GroupOpenID != "" }
func inC2C(c *Ctx) bool   { return c.Origin().UserOpenID != "" }

const testFace = `<faceType=1,faceId="111",ext="eyJ0ZXh0Ijoi5Y+v5oCcIn0=">`

var textTests = []struct {
	name  string
	ev    event.Event
	text  string
	plain string
}{
	{"at bot", groupMessage("t whoami", true), "t whoami", "t whoami"},
	{"at bot and a member", groupMessage(" 禁言 <@M2> 10 ", true), "禁言 <@M2> 10", "禁言 10"},
	{"at bot at the end", &event.GroupMessage{
		Message:  event.Message{Content: "t whoami <@BOT1>"},
		Mentions: []event.Mention{{ID: "BOT1", MemberOpenID: "BOT1", Bot: true, IsYou: true, Scope: "single"}},
	}, "t whoami", "t whoami"},
	{"at a member", &event.GroupMessage{
		Message:  event.Message{Content: "<@M2> ping"},
		Mentions: []event.Mention{{ID: "M2", MemberOpenID: "M2", Scope: "single"}},
	}, "<@M2> ping", "ping"},
	{"faces and at all", groupEvent(" 你好 " + testFace + " 大家" + testFace + "<@all>"), "你好 " + testFace + " 大家" + testFace + "<@all>", "你好 大家"},
	{"not tags", groupEvent("a  b <@ x> <b> 1<2"), "a  b <@ x> <b> 1<2", "a  b <@ x> <b> 1<2"},
}

func TestTextAndPlainText(t *testing.T) {
	b, _ := newTestBot()
	for _, tt := range textTests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCtx(t, b, tt.ev)
			if got := c.Text(); got != tt.text {
				t.Errorf("Text() = %q, want %q", got, tt.text)
			}
			if got := c.PlainText(); got != tt.plain {
				t.Errorf("PlainText() = %q, want %q", got, tt.plain)
			}
		})
	}
}

var nicknameTests = []struct {
	name string
	ev   *event.GroupMessage
	toMe bool
	text string
}{
	{"space", groupMessage("猫 签到", false), true, "签到"},
	{"chinese comma", groupMessage("猫，签到", false), true, "签到"},
	{"ascii comma and a space", groupMessage("猫, 签到", false), true, "签到"},
	{"chinese colon", groupMessage("猫：签到", false), true, "签到"},
	{"ascii colon", groupMessage("猫:签到", false), true, "签到"},
	{"nickname only", groupMessage(" 猫 ", false), true, ""},
	{"second nickname", groupMessage("小猫 签到", false), true, "签到"},
	{"after the bot mention", groupMessage("猫 签到", true), true, "签到"},
	{"no separator", groupMessage("猫咪真可爱", false), false, "猫咪真可爱"},
	{"not at the start", groupMessage("签到 猫", false), false, "签到 猫"},
}

func TestNicknames(t *testing.T) {
	b, _ := newTestBot(WithNicknames("猫", "小猫"))
	for _, tt := range nicknameTests {
		t.Run(tt.name, func(t *testing.T) {
			c := newCtx(t, b, tt.ev)
			if got := c.IsToMe(); got != tt.toMe {
				t.Errorf("IsToMe() = %v, want %v", got, tt.toMe)
			}
			if got := c.Text(); got != tt.text {
				t.Errorf("Text() = %q, want %q", got, tt.text)
			}
		})
	}
}

func FuzzText(f *testing.F) {
	for _, tt := range textTests {
		m, _ := event.MessageOf(tt.ev)
		f.Add(m.Content)
	}
	for _, tt := range nicknameTests {
		f.Add(tt.ev.Content)
	}
	b, _ := newTestBot(WithNicknames("猫"))
	f.Fuzz(func(t *testing.T, content string) {
		ev := &event.GroupMessage{
			Message:  event.Message{Content: content},
			Mentions: []event.Mention{{MemberOpenID: "BOT1", IsYou: true, Scope: "single"}},
		}
		c := newCtx(t, b, ev)
		text, plain := c.Text(), c.PlainText()
		if len(plain) > len(text) || len(text) > len(content) {
			t.Fatalf("content %q: Text() = %q, PlainText() = %q, want each no longer than the one before", content, text, plain)
		}
	})
}

func TestRouteOrder(t *testing.T) {
	b, _ := newTestBot()
	var hits []string
	errFirst, errLast := errors.New("first"), errors.New("last")
	hit := func(name string, err error) Handler {
		return func(c *Ctx) error {
			r := c.Route()
			hits = append(hits, fmt.Sprintf("%s %q %q", name, r.Plugin, r.Matched))
			return err
		}
	}
	p1, p2 := NewPlugin("p1"), NewPlugin("p2")
	b.OnMessage().Priority(5).Handle(hit("bot 5", nil))
	b.OnMessage().Continue().Handle(hit("bot 0", nil))
	p1.OnCommand("ping").Priority(-1).Continue().Handle(hit("p1 -1", errFirst))
	p1.OnKeyword("in").Continue().Handle(hit("p1 0", nil))
	p1.OnMessage().Continue().Handle(hit("p1 0 second", nil))
	p2.OnPrefix("pi").Priority(-1).Continue().Handle(hit("p2 -1", nil))
	p2.OnFullMatch("ping").Handle(hit("p2 0", errLast))
	p2.OnMessage().Handle(hit("p2 0 second", nil))
	install(t, b, p1)
	install(t, b, p2)

	_, err := handle(t, b, groupEvent("ping"))
	want := []string{
		`p1 -1 "p1" "ping"`,
		`p2 -1 "p2" "pi"`,
		`bot 0 "" ""`,
		`p1 0 "p1" "in"`,
		`p1 0 second "p1" ""`,
		`p2 0 "p2" "ping"`,
	}
	if !slices.Equal(hits, want) {
		t.Fatalf("handlers ran in this order:\n%s\nwant\n%s", strings.Join(hits, "\n"), strings.Join(want, "\n"))
	}
	if !errors.Is(err, errFirst) || !errors.Is(err, errLast) {
		t.Fatalf("error = %v, want both handler errors", err)
	}
}

func TestSkipRoute(t *testing.T) {
	b, _ := newTestBot()
	var log []string
	var after Route // 事件级中间件在 next 返回之后拿到的 Route
	b.Use(func(next Handler) Handler {
		return func(c *Ctx) error {
			err := next(c)
			after = c.Route()
			return err
		}
	})
	b.UseRoute(func(next Handler) Handler {
		return func(c *Ctx) error {
			if err := next(c); err != nil {
				return fmt.Errorf("route middleware: %w", err)
			}
			return nil
		}
	})
	b.OnCommand("ping").Handle(func(*Ctx) error {
		log = append(log, "ping skips")
		return SkipRoute
	})
	b.OnMessage().Priority(1).Continue().Handle(func(*Ctx) error {
		log = append(log, "fallback")
		return nil
	})
	b.OnKeyword("ping").Priority(2).Handle(func(*Ctx) error {
		log = append(log, "keyword skips")
		return SkipRoute
	})
	if _, err := handle(t, b, groupEvent("ping")); err != nil {
		t.Fatalf("error = %v, want nil", err)
	}
	if want := []string{"ping skips", "fallback", "keyword skips"}; !slices.Equal(log, want) {
		t.Fatalf("log = %q, want %q", log, want)
	}
	if after.Kind != RouteMessage {
		t.Fatalf("Route() after next = %+v, want the fallback route registered with OnMessage", after)
	}
}

func TestPluginRules(t *testing.T) {
	var log []string
	logged := func(name string, r Rule) Rule {
		return func(c *Ctx) bool {
			log = append(log, name)
			return r(c)
		}
	}
	hit := func(name string) Handler {
		return func(*Ctx) error {
			log = append(log, name)
			return nil
		}
	}
	b, _ := newTestBot()
	p := NewPlugin("p")
	p.OnCommand("a").Rules(logged("route rule", func(*Ctx) bool { return true })).Handle(hit("p a"))
	p.Rules(logged("plugin rule", inGroup))
	p.OnCommand("b").Handle(hit("p b"))
	install(t, b, p)
	b.OnMessage().Priority(1).Handle(hit("bot"))

	tests := []struct {
		name string
		ev   event.Event
		want []string
	}{
		{"a in a group", groupEvent("a"), []string{"plugin rule", "route rule", "p a"}},
		{"a in c2c", c2cEvent("a"), []string{"plugin rule", "bot"}},
		{"b in a group", groupEvent("b"), []string{"plugin rule", "p b"}},
		{"b in c2c", c2cEvent("b"), []string{"plugin rule", "bot"}},
	}
	for _, tt := range tests {
		log = nil
		if _, err := handle(t, b, tt.ev); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(log, tt.want) {
			t.Errorf("%s: log = %v, want %v", tt.name, log, tt.want)
		}
	}
}

func TestMiddlewareOrder(t *testing.T) {
	b, _ := newTestBot()
	var log []string
	mw := func(name string) Middleware {
		return func(next Handler) Handler {
			return func(c *Ctx) error {
				log = append(log, name+" before")
				err := next(c)
				log = append(log, name+" after")
				return err
			}
		}
	}
	hit := func(name string) Handler {
		return func(*Ctx) error {
			log = append(log, name)
			return nil
		}
	}
	b.Use(mw("use1"), mw("use2"))
	b.UseRoute(mw("route"))
	p := NewPlugin("p")
	p.UseRoute(mw("plugin1"), mw("plugin2"))
	p.OnCommand("ping").Handle(hit("plugin handler"))
	install(t, b, p)
	b.OnCommand("pong").Handle(hit("bot handler"))

	tests := []struct {
		text string
		want []string
	}{
		{"ping", []string{
			"use1 before", "use2 before", "route before", "plugin1 before", "plugin2 before",
			"plugin handler",
			"plugin2 after", "plugin1 after", "route after", "use2 after", "use1 after",
		}},
		{"pong", []string{"use1 before", "use2 before", "route before", "bot handler", "route after", "use2 after", "use1 after"}},
		{"other", []string{"use1 before", "use2 before", "use2 after", "use1 after"}},
	}
	for _, tt := range tests {
		log = nil
		if _, err := handle(t, b, groupEvent(tt.text)); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(log, tt.want) {
			t.Errorf("%s: log = %v\nwant %v", tt.text, log, tt.want)
		}
	}
}

type valueKey struct{}

func TestNoTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const timeout = 3 * time.Second
		var logs bytes.Buffer
		b, _ := newTestBot(WithHandlerTimeout(timeout), WithLogger(slog.New(slog.NewJSONHandler(&logs, nil))))
		b.Use(func(next Handler) Handler {
			return func(c *Ctx) error { return next(c.WithContext(context.WithValue(c, valueKey{}, "v"))) }
		})
		type result struct {
			hasDeadline     bool
			errAfterTimeout error
			errAtEnd        error
			ran             time.Duration
			value           any
		}
		results := make(chan result, 1)
		b.OnCommand("wait").NoTimeout().Handle(func(c *Ctx) error {
			begin := time.Now()
			var r result
			_, r.hasDeadline = c.Deadline()
			time.Sleep(2 * timeout)
			r.errAfterTimeout = c.Err()
			<-c.Done()
			r.errAtEnd, r.ran, r.value = c.Err(), time.Since(begin), c.Value(valueKey{})
			results <- r
			return nil
		})
		start(t, b)
		dispatch(t, b, groupMsg("1", "m1", "wait"))
		time.Sleep(time.Hour)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := b.Shutdown(ctx); err != nil {
			t.Fatal(err)
		}
		got := await(t, results, "the handler")
		want := result{errAtEnd: context.Canceled, ran: time.Hour + time.Second, value: "v"}
		if got != want {
			t.Fatalf("handler saw %+v, want %+v", got, want)
		}
		if got := problems(t, logs.Bytes()); len(got) != 0 {
			t.Fatalf("logged %q, want nothing at Warn or Error", got)
		}
	})
}

func TestCommandArgsCanFollowTheNameDirectly(t *testing.T) {
	type command struct {
		names   []string
		noSpace bool
	}
	atBot := func(content string) *event.GroupMessage {
		m := groupMessage("", true)
		m.Content = content
		return m
	}
	tests := []struct {
		name     string
		commands []command
		ev       event.Event
		want     *Route // nil 表示不命中，Kind 和 Plugin 不用填
	}{
		{"attached args", []command{{[]string{"骰子"}, true}}, groupEvent("骰子2d6"),
			&Route{Patterns: []string{"骰子"}, Matched: "骰子", Args: "2d6", NoSpace: true}},
		{"attached args without AllowNoSpace", []command{{[]string{"骰子"}, false}}, groupEvent("骰子2d6"), nil},
		{"space", []command{{[]string{"骰子"}, true}}, groupEvent("骰子 2d6"),
			&Route{Patterns: []string{"骰子"}, Matched: "骰子", Args: "2d6"}},
		{"full-width space", []command{{[]string{"骰子"}, true}}, groupEvent("骰子　2d6"),
			&Route{Patterns: []string{"骰子"}, Matched: "骰子", Args: "2d6"}},
		{"digits and chinese after the name", []command{{[]string{"汇率"}, true}}, groupEvent("汇率100美元 "),
			&Route{Patterns: []string{"汇率"}, Matched: "汇率", Args: "100美元", NoSpace: true}},
		{"second name of a command", []command{{[]string{"骰子", "roll"}, true}}, groupEvent("roll2d6"),
			&Route{Patterns: []string{"骰子", "roll"}, Matched: "roll", Args: "2d6", NoSpace: true}},
		{"slash prefix", []command{{[]string{"骰子"}, true}}, groupEvent("/骰子2d6"),
			&Route{Patterns: []string{"骰子"}, Matched: "骰子", Args: "2d6", NoSpace: true}},
		{"at bot right before the name", []command{{[]string{"骰子"}, true}}, atBot("<@BOT1>骰子2d6"),
			&Route{Patterns: []string{"骰子"}, Matched: "骰子", Args: "2d6", NoSpace: true}},
		{"longest name", []command{{[]string{"记忆"}, true}, {[]string{"记忆添加"}, true}}, groupEvent("记忆添加买牛奶"),
			&Route{Patterns: []string{"记忆添加"}, Matched: "记忆添加", Args: "买牛奶", NoSpace: true}},
		{"shorter name", []command{{[]string{"记忆"}, true}, {[]string{"记忆添加"}, true}}, groupEvent("记忆查看"),
			&Route{Patterns: []string{"记忆"}, Matched: "记忆", Args: "查看", NoSpace: true}},
		{"space before a shorter attached name", []command{{[]string{"骰"}, true}, {[]string{"骰子"}, false}}, groupEvent("骰子 2d6"),
			&Route{Patterns: []string{"骰子"}, Matched: "骰子", Args: "2d6"}},
		{"longest among names allowing no space", []command{{[]string{"骰"}, true}, {[]string{"骰子"}, false}}, groupEvent("骰子2d6"),
			&Route{Patterns: []string{"骰"}, Matched: "骰", Args: "子2d6", NoSpace: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, _ := newTestBot()
			var got *Route
			for i, cmd := range tt.commands {
				// 先注册的优先级更高，读法与优先级无关。
				m := b.OnCommand(cmd.names...).Priority(-i)
				if cmd.noSpace {
					m.AllowNoSpace()
				}
				m.Handle(func(c *Ctx) error {
					if got != nil {
						t.Errorf("a second route matched: %+v after %+v", c.Route(), *got)
					}
					r := c.Route()
					got = &r
					return nil
				})
			}
			if _, err := handle(t, b, tt.ev); err != nil {
				t.Fatal(err)
			}
			if tt.want != nil {
				tt.want.Kind = RouteCommand
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Route() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestSkippedCommandIsNotReadAsAShorterCommand(t *testing.T) {
	b, _ := newTestBot()
	var log []string
	b.OnCommand("记忆添加").AllowNoSpace().Handle(func(*Ctx) error { return SkipRoute })
	b.OnCommand("记忆").AllowNoSpace().Handle(func(c *Ctx) error {
		log = append(log, "记忆 "+c.Route().Args)
		return nil
	})
	b.OnPrefix("记忆").Priority(1).Handle(func(c *Ctx) error {
		log = append(log, "prefix "+c.Route().Args)
		return nil
	})
	if _, err := handle(t, b, groupEvent("记忆添加买牛奶")); err != nil {
		t.Fatal(err)
	}
	if want := []string{"prefix 添加买牛奶"}; !slices.Equal(log, want) {
		t.Fatalf("log = %q, want %q", log, want)
	}
}
