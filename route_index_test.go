package zerino

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/DiheMoe/ZerinoBot/event"
)

func TestFirstWord(t *testing.T) {
	for _, tc := range []struct {
		s      string
		maxLen int
		word   string
		ok     bool
	}{
		{"天气 北京", 6, "天气", true},
		{"天气", 6, "天气", true},
		{"天气预报", 6, "天气预报", false},
		{"天气\u3000北京", 6, "天气", true},
		{"ping\tx", 4, "ping", true},
		{"", 4, "", true},
		{strings.Repeat("长", 1000), 6, strings.Repeat("长", 1000), false},
	} {
		word, ok := firstWord(tc.s, tc.maxLen)
		if ok != tc.ok || ok && word != tc.word {
			t.Errorf("firstWord(%q, %d) = %q, %v; want %q, %v", tc.s, tc.maxLen, word, ok, tc.word, tc.ok)
		}
	}
}

type routeHit struct {
	label string
	route Route
}

// routeLinear 是建索引之前逐条检查全部路由的实现，作为差分测试的参照。
func routeLinear(b *Bot, c *Ctx) error {
	if !allPass(c, b.rules) {
		return nil
	}
	_, isMsg := event.MessageOf(c.ev)
	routes := b.table.Load().routes
	var text string
	var reads []commandRead
	if isMsg {
		text = c.Text()
		reads = readCommandsLinear(routes, b.cfg.commandPrefixes, text)
	}
	var errs []error
	for i := range routes {
		r := &routes[i]
		if r.text && !isMsg {
			continue
		}
		var m Route
		var ok bool
		if r.info.Kind == RouteCommand {
			m, ok = r.matchCommand(reads)
		} else {
			m, ok = r.match(c, text)
		}
		if !ok {
			continue
		}
		hit := m
		hit.Kind, hit.Plugin, hit.Patterns = r.info.Kind, r.info.Plugin, r.info.Patterns
		handled, err := r.call(c, &hit)
		if !handled {
			continue
		}
		if err != nil {
			errs = append(errs, err)
		}
		if !r.cont {
			break
		}
	}
	return errors.Join(errs...)
}

// readCommandsLinear 逐条检查全部命令路由读出命令，作为 routeIndex.candidates 读法的参照。
func readCommandsLinear(routes []route, prefixes []string, text string) []commandRead {
	var reads []commandRead
	for _, p := range prefixes {
		s, ok := strings.CutPrefix(text, p)
		if !ok {
			continue
		}
		var spaced, longest string
		for i := range routes {
			r := &routes[i]
			if r.info.Kind != RouteCommand {
				continue
			}
			for _, name := range r.info.Patterns {
				rest, ok := strings.CutPrefix(s, name)
				if !ok {
					continue
				}
				if c, _ := utf8.DecodeRuneInString(rest); rest == "" || unicode.IsSpace(c) {
					spaced = name
				} else if r.noSpace && len(name) > len(longest) {
					longest = name
				}
			}
		}
		switch {
		case spaced != "":
			reads = append(reads, commandRead{name: spaced, args: strings.TrimSpace(s[len(spaced):])})
		case longest != "":
			reads = append(reads, commandRead{name: longest, args: strings.TrimSpace(s[len(longest):]), noSpace: true})
		}
	}
	return reads
}

func textCtx(t *testing.T, b *Bot, text string) *Ctx {
	t.Helper()
	p := payload(event.TypeGroupAtMessage, "1", map[string]any{
		"id": "msg-1", "group_openid": "g1", "author": map[string]any{"member_openid": "m1"},
		"content": " " + text, "timestamp": "2026-12-13T10:00:00+08:00",
	})
	ev, err := event.Decode(p)
	if err != nil {
		t.Fatal(err)
	}
	origin, has := event.OriginOf(ev)
	s := &eventState{bot: b, ev: ev, raw: p.Data, origin: origin, hasOrigin: has}
	s.root = Ctx{ctx: context.Background(), eventState: s}
	return &s.root
}

// 建索引后的路由结果须与逐条检查全部路由完全一致：命中哪些路由、顺序以及 Matched、Args、Submatches、NoSpace。
func TestRouteIndexAgreesWithLinearScan(t *testing.T) {
	names := []string{"天气", "天", "天气预报", "help", "h", "ping", "pin", "Ping", "来一份", "!x", "/x", "\xff"}
	prefixes := []string{"来", "来一份", "!", "!!", "/", "天气", "h", "p", "\xe3\x80"}
	fulls := []string{"ping", "天气", "来一份炒饭", "help", "h", "/ping"}
	regexes := []string{`^来一份(.+)$`, `(\d+)元`, `ping`, `(?i)^HELP`}
	words := []string{
		"天气", "天", "预报", "help", "h", "ping", "pin", "Ping", "来一份", "来", "炒饭", "北京", "!", "!!", "/", "#", "／",
		"x", "!x", "/x", "1", "元", " ", "  ", "\u3000", "\t", "\n", "\xff", "\xe3\x80", "\x80", "pong",
	}
	rng := rand.New(rand.NewPCG(3, 4))
	pick := func(from []string, max int) []string {
		var out []string
		for range 1 + rng.IntN(max) {
			out = append(out, from[rng.IntN(len(from))])
		}
		return out
	}
	for bot := range 300 {
		var opts []Option
		if bot%3 == 1 {
			opts = append(opts, WithCommandPrefixes("", "/", "#", "／"))
		}
		if bot%3 == 2 {
			opts = append(opts, WithCommandPrefixes("!", "\xe3\x80"))
		}
		b, _ := newTestBot(opts...)
		var hits []routeHit
		for i := range 1 + rng.IntN(40) {
			var m *Matcher
			var kind string
			switch rng.IntN(8) {
			case 0, 1:
				kind, m = "command", b.OnCommand(pick(names, 3)...)
				if rng.IntN(2) == 0 {
					m.AllowNoSpace()
				}
			case 2, 3:
				kind, m = "prefix", b.OnPrefix(pick(prefixes, 3)...)
			case 4:
				kind, m = "full", b.OnFullMatch(pick(fulls, 2)...)
			case 5:
				kind, m = "suffix", b.OnSuffix(pick(words, 2)...)
			case 6:
				kind, m = "regex", b.OnRegex(regexes[rng.IntN(len(regexes))])
			default:
				kind, m = "message", b.OnMessage()
			}
			label := fmt.Sprintf("%s#%d", kind, i)
			m.Priority(rng.IntN(5) - 2)
			if rng.IntN(3) == 0 {
				m.Continue()
			}
			if rng.IntN(5) == 0 {
				m.Rules(func(c *Ctx) bool { return len(c.Text())%3 != 0 })
			}
			skip := rng.IntN(5) == 0
			m.Handle(func(c *Ctx) error {
				hits = append(hits, routeHit{label, c.Route()})
				if skip {
					return SkipRoute
				}
				return nil
			})
		}
		if err := b.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		for range 300 {
			var sb strings.Builder
			for range rng.IntN(5) {
				sb.WriteString(words[rng.IntN(len(words))])
			}
			text := sb.String()

			hits = nil
			_ = b.routeEvent(textCtx(t, b, text))
			got := hits
			hits = nil
			_ = routeLinear(b, textCtx(t, b, text))
			want := hits
			if !slices.EqualFunc(got, want, func(x, y routeHit) bool {
				return x.label == y.label && x.route.Kind == y.route.Kind && x.route.Matched == y.route.Matched &&
					x.route.Args == y.route.Args && slices.Equal(x.route.Submatches, y.route.Submatches) &&
					x.route.NoSpace == y.route.NoSpace
			}) {
				t.Fatalf("bot %d, text %q:\n got  %+v\n want %+v", bot, text, got, want)
			}
		}
		if err := b.Shutdown(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}
