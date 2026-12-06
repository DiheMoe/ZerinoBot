package argparse

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

var splitArgsTests = []struct {
	name string
	in   string
	want []string // nil 表示返回错误
}{
	{"whitespace", " a  b\tc\u3000d ", []string{"a", "b", "c", "d"}},
	{"double quotes", `--reason "刷 屏" x`, []string{"--reason", "刷 屏", "x"}},
	{"single quotes keep everything", `'a\ b"c'`, []string{`a\ b"c`}},
	{"escapes outside quotes", `a\ b \"c\" d\\e`, []string{"a b", `"c"`, `d\e`}},
	{"escapes in double quotes", `"say \"hi\""`, []string{`say "hi"`}},
	{"other backslashes kept", `\d+ "C:\Users"`, []string{`\d+`, `C:\Users`}},
	{"quotes joined to text", `a"b c"'d'`, []string{"ab cd"}},
	{"empty quotes", `"" ''`, []string{"", ""}},
	{"unclosed quote", `a "b 'c`, nil},
	{"chinese double quotes", `--reason “刷 屏” x`, []string{"--reason", "刷 屏", "x"}},
	{"chinese single quotes keep everything", `‘a\ b“c’`, []string{`a\ b“c`}},
	{"only the matching quote closes", `"a ” b" “c " d”`, []string{"a ” b", `c " d`}},
	{"closing quotes outside quotes are text", `it’s ”x`, []string{"it’s", "”x"}},
	{"escaped chinese quotes", `\“a b\”`, []string{"“a", "b”"}},
	{"unclosed chinese quote", `a “b c`, nil},
}

func TestSplitArgs(t *testing.T) {
	for _, tt := range splitArgsTests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := splitArgs(tt.in)
			if tt.want == nil {
				if err == nil {
					t.Fatalf("splitArgs(%q) = %q, want an error", tt.in, got)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("splitArgs(%q) = %q, %v, want %q", tt.in, got, err, tt.want)
			}
		})
	}
}

func FuzzSplitArgs(f *testing.F) {
	for _, tt := range splitArgsTests {
		f.Add(tt.in)
	}
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	f.Fuzz(func(t *testing.T, s string) {
		args, err := splitArgs(s)
		if err != nil {
			return
		}
		quoted := make([]string, len(args))
		for i, arg := range args {
			quoted[i] = `"` + escape.Replace(arg) + `"`
		}
		again, err := splitArgs(strings.Join(quoted, " "))
		if err != nil || !slices.Equal(again, args) {
			t.Fatalf("splitArgs(%q) = %q, splitting them quoted again = %q, %v", s, args, again, err)
		}
	})
}
