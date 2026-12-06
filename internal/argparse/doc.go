// Package argparse 把一段文字按命令行的写法拆成参数，再用 flag 包把参数解析进一个结构体。
//
// 拆分和解析的规则写在 zerino.Ctx.ParseArgs 的文档里，ParseArgs 是这个包唯一的调用方。
// 用户只能通过 ParseArgs 遇到这个包的 panic，所以 panic 的信息以 zerino: ParseArgs 开头。
package argparse
