package zerino

import (
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestRequiredLiteral(t *testing.T) {
	for _, tc := range []struct {
		pattern string
		lit     string
		fold    bool
	}{
		{`(\d+)元`, "元", false},
		{`(?i)bv[0-9a-z]{10}`, "BV", true},
		{`.*天气预报.*`, "天气预报", false},
		{`(\S+)\s*说：(.+)`, "说：", false},
		{`(?i)天气`, "天气", false},
		{`(?i)kb\d`, "", false}, // k 会折叠到 K（U+212A）
		{`(?i)xs`, "", false},   // s 会折叠到 ſ（U+017F）
		{`(元|圆)`, "", false},
		{`a\x{FFFD}b`, "", false},
	} {
		lit, fold := requiredLiteral(tc.pattern)
		if lit != tc.lit || fold != tc.fold {
			t.Errorf("requiredLiteral(%q) = %q, %v; want %q, %v", tc.pattern, lit, fold, tc.lit, tc.fold)
		}
	}
}

// 预筛只能跳过必然不命中的文本，结果须与直接调用 FindStringSubmatch 完全一致。
func TestRegexPrefilterAgreesWithRegexp(t *testing.T) {
	patterns := []string{
		`(\d+)元`, `(?i)bv[0-9a-z]{10}`, `.*天气预报.*`, `(\S+)\s*说：(.+)`, `https?://\S+`, `^来一份(.+)$`,
		`(?i)kb\d`, `(?i)xs`, `(?i)ab|cd`, `a+b*元{2,3}`, `(?i)天气`, `(?i)VV\d`, `x(?:yz)+`, `(?:ab)?cd`,
		`a\x{FFFD}b`, `(?i)[a-z]+元`, `(?s)元.说`, `(元|圆)`, `(?i)@a`, "(?i)`a",
	}
	hits := []string{
		"价格 100元", "看 BV1xy2ab3cd4 这个", "bV1234567890", "Bv12345678ab", "明天天气预报呢", "小明 说：你好",
		"https://a.b", "来一份炒饭", "kb1", "Kb1", "Kb2", "xs", "Xſ", "xS", "ab", "cd", "aab元元", "xyzyz",
		"a\xffb", "a�b", "Q元\n说", "圆", "@a", "@A", "`a", "`A", "天气",
	}
	alphabet := []string{
		"a", "b", "B", "v", "V", "k", "K", "K", "s", "S", "ſ", "x", "X", "y", "z", "c", "d",
		"元", "圆", "说", "：", "天气", "预报", "http", "://", "1", "2", " ", "\n", "\xff", "�", "来一份", "@", "`", "@A", "`a",
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for _, p := range patterns {
		re := regexp.MustCompile(p)
		match := regexMatch(p)
		check := func(text string) {
			want := re.FindStringSubmatch(text)
			got, ok := match(nil, text)
			if ok != (want != nil) || !slices.Equal(got.Submatches, want) {
				t.Fatalf("pattern %q, text %q: got %q (%v), want %q", p, text, got.Submatches, ok, want)
			}
		}
		for _, text := range hits {
			check(text)
		}
		for range 20000 {
			var b strings.Builder
			for range rng.IntN(14) {
				b.WriteString(alphabet[rng.IntN(len(alphabet))])
			}
			check(b.String())
		}
	}
}
