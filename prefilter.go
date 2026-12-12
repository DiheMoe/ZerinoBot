package zerino

import (
	"regexp/syntax"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// requiredLiteral 返回正则每次命中都必须包含的最长字面量，fold 表示须按 ASCII 忽略大小写比较，找不到时返回空串。
func requiredLiteral(pattern string) (lit string, fold bool) {
	re, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return "", false
	}
	return requiredIn(re.Simplify())
}

func requiredIn(re *syntax.Regexp) (string, bool) {
	switch re.Op {
	case syntax.OpLiteral:
		return literalOf(re)
	case syntax.OpCapture, syntax.OpPlus:
		return requiredIn(re.Sub[0])
	case syntax.OpRepeat:
		if re.Min > 0 {
			return requiredIn(re.Sub[0])
		}
	case syntax.OpConcat:
		best, bestFold := "", false
		for _, sub := range re.Sub {
			s, f := requiredIn(sub)
			if len(s) > len(best) || len(s) == len(best) && bestFold && !f {
				best, bestFold = s, f
			}
		}
		return best, bestFold
	}
	return "", false
}

func literalOf(re *syntax.Regexp) (string, bool) {
	// 非法 UTF-8 字节在 regexp 中按 U+FFFD 匹配，strings.Contains 做不到。
	if slices.Contains(re.Rune, utf8.RuneError) {
		return "", false
	}
	s := string(re.Rune)
	if re.Flags&syntax.FoldCase == 0 {
		return s, false
	}
	folds := false
	for _, r := range re.Rune {
		if unicode.SimpleFold(r) == r {
			continue
		}
		// k 和 s 还会折叠到 K（U+212A）和 ſ（U+017F），非 ASCII 字母同理，只处理其余 ASCII 字母。
		if r >= utf8.RuneSelf || strings.ContainsRune("kKsS", r) {
			return "", false
		}
		folds = true
	}
	return s, folds
}

func containsLiteral(text, lit string, fold bool) bool {
	if !fold {
		return strings.Contains(text, lit)
	}
	c := lit[0]
	firsts := []byte{c}
	if lower := c | 0x20; 'a' <= lower && lower <= 'z' {
		firsts = []byte{lower, lower &^ 0x20}
	}
	for _, f := range firsts {
		for t := text; len(t) >= len(lit); {
			i := strings.IndexByte(t, f)
			if i < 0 || len(t)-i < len(lit) {
				break
			}
			if strings.EqualFold(t[i:i+len(lit)], lit) {
				return true
			}
			t = t[i+1:]
		}
	}
	return false
}
