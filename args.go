package zerino

import (
	"fmt"
	"slices"

	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/internal/argparse"
)

// ParseArgs 把命令参数 c.Route().Args 按命令行写法解析进 v 指向的结构体。
//
// 参数以空白分隔（含全角空格），支持英文与中文单双引号，引号可与其他文字连写。
// 在单引号外，反斜杠仅转义空白、引号和反斜杠，其余原样保留。
//
// 结构体中带 flag 标签的导出字段为 flag，usage 标签为其说明，支持 string、bool、int、int64、float64、time.Duration 和可重复的 []string。
// 位置参数按顺序写入标签为 flag:",args" 的 []string 字段，支持写在 flag 之前，首个 -- 之后均为位置参数。
// 调用前的字段值作为默认值，用户传入的 []string flag 会替换默认值。
//
// 真实 @ 成员的标记（见 [Ctx.MentionedMembers]）和 @ 全体成员的 <@all> 会从位置参数中跳过，但可作为 flag 的值，用户手打的 <@openid> 按普通位置参数处理。
//
// 用户输入有误或传入未定义的 -h/-help 时返回带用法说明的错误，可直接回复给用户，后者包装了 [flag.ErrHelp]。
// v 不是结构体指针、字段标签或类型不合法、flag 重名，或当前路由不是命令、前缀、后缀路由时 panic。
func (c *Ctx) ParseArgs(v any) error {
	r := c.Route()
	switch r.Kind {
	case RouteCommand, RoutePrefix, RouteSuffix:
	default:
		panic("zerino: ParseArgs works only in command, prefix and suffix routes, the routes that have Args")
	}
	mentions := event.MentionsOf(c.ev)
	isMention := func(word string) bool { return isMentionTag(word, mentions) }
	if err := argparse.Parse(r.Matched, r.Args, v, isMention); err != nil {
		return fmt.Errorf("zerino: parse args: %w", err)
	}
	return nil
}

func isMentionTag(word string, mentions []event.Mention) bool {
	return slices.ContainsFunc(mentions, func(m event.Mention) bool {
		return (m.Scope == "all" || m.MemberOpenID != "") && word == m.Tag()
	})
}
