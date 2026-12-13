package argparse

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Parse 将 text 拆分为参数并解析进 v 指向的结构体，name 为用法中的命令名，skip 返回 true 的位置参数会被忽略。
// 用户输入有误或传入未定义 -h/-help（包装 [flag.ErrHelp]）时返回带用法的错误，v 定义不合法时 panic。
func Parse(name, text string, v any, skip func(word string) bool) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	argsField := defineFlags(fs, v)
	if err := parseArgs(fs, text, argsField, skip); err != nil {
		var usage strings.Builder
		fs.SetOutput(&usage)
		fs.Usage()
		return fmt.Errorf("%w\n%s", err, strings.TrimSuffix(usage.String(), "\n"))
	}
	return nil
}

func parseArgs(fs *flag.FlagSet, text string, argsField *[]string, skip func(word string) bool) error {
	words, err := splitArgs(text)
	if err != nil {
		return err
	}
	var afterDashes []string
	if i := terminator(fs, words); i >= 0 {
		words, afterDashes = words[:i], words[i+1:]
	}
	// flag 遇到首个位置参数即停止，逐个取出位置参数以继续解析后续 flag。
	var positional []string
	for {
		if err := fs.Parse(words); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		positional = append(positional, fs.Arg(0))
		words = fs.Args()[1:]
	}
	positional = append(positional, afterDashes...)
	positional = slices.DeleteFunc(positional, skip)
	if len(positional) > 0 {
		if argsField == nil {
			return fmt.Errorf("unexpected argument %q", positional[0])
		}
		*argsField = positional
	}
	return nil
}

// terminator 返回结束 flag 的 -- 的下标，没有时返回 -1。
// 与 flag 包一致，紧跟在需要取值的 flag 之后的 -- 是该 flag 的值，不是结束符。
func terminator(fs *flag.FlagSet, words []string) int {
	isValue := false
	for i, w := range words {
		switch {
		case isValue:
			isValue = false
		case w == "--":
			return i
		default:
			isValue = needsValue(fs, w)
		}
	}
	return -1
}

// needsValue 报告 word 是否为把下一个参数当作值的 flag，即不带 = 的非布尔 flag。
func needsValue(fs *flag.FlagSet, word string) bool {
	name, ok := strings.CutPrefix(word, "-")
	if !ok {
		return false
	}
	name = strings.TrimPrefix(name, "-")
	if name == "" || strings.Contains(name, "=") {
		return false
	}
	f := fs.Lookup(name)
	if f == nil {
		return false
	}
	b, ok := f.Value.(interface{ IsBoolFlag() bool })
	return !ok || !b.IsBoolFlag()
}

func defineFlags(fs *flag.FlagSet, v any) (argsField *[]string) {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.Elem().Kind() != reflect.Struct {
		panic(fmt.Sprintf("zerino: ParseArgs needs a non-nil pointer to a struct, got %T", v))
	}
	s := rv.Elem()
	for i := range s.NumField() {
		field := s.Type().Field(i)
		tag, ok := field.Tag.Lookup("flag")
		if !ok {
			continue
		}
		if !field.IsExported() {
			panic("zerino: ParseArgs: field " + field.Name + " with a flag tag is not exported")
		}
		p := s.Field(i).Addr().Interface()
		name, option, _ := strings.Cut(tag, ",")
		if name == "" && option == "args" {
			list, ok := p.(*[]string)
			if !ok || argsField != nil {
				panic("zerino: ParseArgs: the args field " + field.Name + " must be the only one and a []string")
			}
			argsField = list
			continue
		}
		if name == "" || option != "" {
			panic(fmt.Sprintf("zerino: ParseArgs: bad flag tag %q on field %s", tag, field.Name))
		}
		usage := field.Tag.Get("usage")
		switch p := p.(type) {
		case *string:
			fs.StringVar(p, name, *p, usage)
		case *bool:
			fs.BoolVar(p, name, *p, usage)
		case *int:
			fs.IntVar(p, name, *p, usage)
		case *int64:
			fs.Int64Var(p, name, *p, usage)
		case *float64:
			fs.Float64Var(p, name, *p, usage)
		case *time.Duration:
			fs.DurationVar(p, name, *p, usage)
		case *[]string:
			fs.Var(&stringsFlag{p: p}, name, usage)
		default:
			panic(fmt.Sprintf("zerino: ParseArgs: unsupported type %s of field %s", field.Type, field.Name))
		}
	}
	return argsField
}

type stringsFlag struct {
	p   *[]string
	set bool
}

func (f *stringsFlag) String() string {
	// flag 包会对零值调用 String 比较默认值，此时 p 为 nil。
	if f.p == nil {
		return ""
	}
	return strings.Join(*f.p, ",")
}

func (f *stringsFlag) Set(s string) error {
	if !f.set {
		*f.p, f.set = nil, true
	}
	*f.p = append(*f.p, s)
	return nil
}

func splitArgs(s string) ([]string, error) {
	var (
		args    []string
		word    strings.Builder
		inArg   bool
		closing rune
	)
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case closing != 0 && r == closing:
			closing = 0
		case closing == '\'' || closing == '’':
			word.WriteRune(r)
		case r == '\\' && i+1 < len(runes) && isEscapable(runes[i+1]):
			i++
			word.WriteRune(runes[i])
			inArg = true
		case closing != 0:
			word.WriteRune(r)
		case closingQuote(r) != 0:
			closing, inArg = closingQuote(r), true
		case unicode.IsSpace(r):
			if inArg {
				args = append(args, word.String())
				word.Reset()
				inArg = false
			}
		default:
			word.WriteRune(r)
			inArg = true
		}
	}
	if closing != 0 {
		return nil, errors.New("unclosed quote")
	}
	if inArg {
		args = append(args, word.String())
	}
	return args, nil
}

func closingQuote(r rune) rune {
	switch r {
	case '"', '\'':
		return r
	case '“':
		return '”'
	case '‘':
		return '’'
	}
	return 0
}

func isEscapable(r rune) bool {
	return unicode.IsSpace(r) || r == '\\' || strings.ContainsRune(`"'“”‘’`, r)
}
