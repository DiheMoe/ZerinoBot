package zerino

import (
	"errors"
	"flag"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DiheMoe/ZerinoBot/event"
)

func argsCtx(t *testing.T, args string) *Ctx {
	b, _ := newTestBot()
	m := groupMessage("cmd "+args, false)
	m.Mentions = []event.Mention{{ID: "A", MemberOpenID: "A", Scope: "single"}, {Username: "全体成员", IsYou: true, Scope: "all"}}
	c := newCtx(t, b, m)
	c.matched.Store(&Route{Kind: RouteCommand, Patterns: []string{"cmd"}, Matched: "cmd", Args: args})
	return c
}

type allArgs struct {
	S    string        `flag:"s" usage:"一段文字"`
	B    bool          `flag:"b"`
	I    int           `flag:"i"`
	I64  int64         `flag:"i64"`
	F    float64       `flag:"f"`
	D    time.Duration `flag:"d"`
	L    []string      `flag:"l"`
	Rest []string      `flag:",args"`
}

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name string
		args string
		want allArgs
	}{
		{"every type", `-s "a b" --b -i -3 -i64 4000000000 -f 1.5 -d 90s -l x -l y p1 p2`,
			allArgs{S: "a b", B: true, I: -3, I64: 4000000000, F: 1.5, D: 90 * time.Second, L: []string{"x", "y"}, Rest: []string{"p1", "p2"}}},
		{"flags after positional arguments", "x --i 10 y -b",
			allArgs{I: 10, B: true, L: []string{"default"}, Rest: []string{"x", "y"}}},
		{"real mentions are not positional arguments", "-s <@A> <@A> <@all> <@FAKE> -i 3",
			allArgs{S: "<@A>", I: 3, L: []string{"default"}, Rest: []string{"<@FAKE>"}}},
		{"double dash ends flags", "-i 1 -- x -i 2",
			allArgs{I: 1, L: []string{"default"}, Rest: []string{"x", "-i", "2"}}},
		{"real mentions after double dash are not positional arguments", "-- -5 <@A> <@all> <@FAKE>",
			allArgs{I: 7, L: []string{"default"}, Rest: []string{"-5", "<@FAKE>"}}},
		// 与 flag 包一致，紧跟在需要取值的 flag 之后的 -- 是它的值而不是结束符，加不加引号都一样。
		{"quoted double dash as a flag value", `-s "--" -b`,
			allArgs{S: "--", B: true, I: 7, L: []string{"default"}}},
		{"double dash as a flag value", "-s -- x -b",
			allArgs{S: "--", B: true, I: 7, L: []string{"default"}, Rest: []string{"x"}}},
		{"double dash after a bool flag ends flags", "-b -- -s x",
			allArgs{B: true, I: 7, L: []string{"default"}, Rest: []string{"-s", "x"}}},
		{"double dash after a flag value ends flags", "-s a -- -b",
			allArgs{S: "a", I: 7, L: []string{"default"}, Rest: []string{"-b"}}},
		{"double dash in an inline flag value", "-s=-- x",
			allArgs{S: "--", I: 7, L: []string{"default"}, Rest: []string{"x"}}},
		{"no arguments keep the defaults", "",
			allArgs{I: 7, L: []string{"default"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := allArgs{I: 7, L: []string{"default"}}
			if err := argsCtx(t, tt.args).ParseArgs(&got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("ParseArgs(%q) = %+v, want %+v", tt.args, got, tt.want)
			}
		})
	}
}

func TestParseArgsUserErrors(t *testing.T) {
	type noRest struct {
		I int `flag:"i" usage:"一个整数"`
	}
	tests := []struct {
		name string
		args string
		v    any
	}{
		{"undefined flag", "-x 1", &allArgs{}},
		{"unclosed quote", `-s "a b`, &allArgs{}},
		{"positional argument without an args field", "-i 1 extra", &noRest{}},
		{"help", "-help", &allArgs{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := argsCtx(t, tt.args).ParseArgs(tt.v)
			if err == nil {
				t.Fatalf("ParseArgs(%q) = nil, want an error", tt.args)
			}
			for _, want := range []string{"Usage of cmd:", "-i int"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("ParseArgs(%q) = %q, want the usage containing %q", tt.args, err, want)
				}
			}
			if help := errors.Is(err, flag.ErrHelp); help != (tt.args == "-help") {
				t.Errorf("errors.Is(%q, flag.ErrHelp) = %v", err, help)
			}
		})
	}
}
