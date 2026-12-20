package zerino

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/event"
	"github.com/DiheMoe/ZerinoBot/store"
)

// Ctx 是处理一个事件时的上下文，实现了 context.Context，可被多个 goroutine 同时使用，但不能复制。
// 交给最外层中间件的 Ctx 在 handler、[WithOnError] 和交互自动回应全部结束后取消，也会因处理超时或 [Bot.Shutdown] 提前取消。
type Ctx struct {
	_ noCopy

	// 创建后不可修改，避免从 c 派生的 ctx 写回后形成循环引用。
	ctx context.Context
	*eventState
}

type noCopy struct{}

func (*noCopy) Lock()   {}
func (*noCopy) Unlock() {}

type eventState struct {
	bot       *Bot
	ev        event.Event
	raw       json.RawMessage
	origin    event.Origin
	hasOrigin bool
	session   string
	responded atomic.Bool
	matched   atomic.Pointer[Route]

	running atomic.Pointer[pluginRun]

	noDeadline atomic.Bool

	// 预留了还没用的被动回复序号是 [seqNext, seqEnd)。
	seqMu   sync.Mutex
	seqNext int64
	seqEnd  int64

	sentMu sync.Mutex
	sent   []api.SentMessage

	root Ctx

	loggerOnce sync.Once
	logger     *slog.Logger

	// 路由匹配时每条文本路由都会读取，按事件缓存。
	textOnce  sync.Once
	textVal   string
	nicknamed bool
}

// Deadline 返回 c 的截止时间，c 没有截止时间时第二个返回值是 false。
func (c *Ctx) Deadline() (time.Time, bool) { return c.ctx.Deadline() }

// Done 返回一个在 c 被取消时关闭的 channel。
func (c *Ctx) Done() <-chan struct{} { return c.ctx.Done() }

// Err 在 c 被取消之后返回取消的原因，之前返回 nil。
func (c *Ctx) Err() error { return c.ctx.Err() }

// Value 返回 c 的 context 里 key 对应的值。
func (c *Ctx) Value(key any) any {
	if _, ok := key.(eventStateKey); ok {
		return c.eventState
	}
	return c.ctx.Value(key)
}

type eventStateKey struct{}

// WithContext 返回使用 ctx、与 c 共享事件状态的新 Ctx，ctx 为 nil 时 panic。
func (c *Ctx) WithContext(ctx context.Context) *Ctx {
	if ctx == nil {
		panic("zerino: nil context")
	}
	return &Ctx{ctx: ctx, eventState: c.eventState}
}

// Event 返回当前事件。
func (c *Ctx) Event() event.Event { return c.ev }

// Raw 返回平台推送的原始事件数据（信封里的 d），返回的切片为只读引用。
func (c *Ctx) Raw() json.RawMessage { return c.raw }

// AppID 返回机器人的 AppID。
func (c *Ctx) AppID() string { return c.bot.appID }

// Bot 返回处理当前事件的 Bot。
func (c *Ctx) Bot() *Bot { return c.bot }

// Origin 返回事件发生的群或单聊及关联的群成员，无对应来源时返回零值。
func (c *Ctx) Origin() event.Origin { return c.origin }

// SessionKey 返回事件所属的会话，可用 [WithSessionKeyFunc] 自定义。
// 在单个实例内，同一会话的事件串行处理，多实例部署时同一会话的事件可能在不同实例上并发处理。
// 默认格式：群成员事件为 g:<群>:<成员>，群级事件为 g:<群>，单聊事件为 u:<用户>，其余为 e:<事件 ID 或随机串>。
func (c *Ctx) SessionKey() string { return c.session }

// Text 返回去掉 @ 机器人标记、首尾空白以及 [WithNicknames] 昵称前缀后的消息文本，非消息事件返回空字符串。
// 保留其余标记，需去除所有标记时用 [Ctx.PlainText]，原始正文见 [event.Message] 的 Content。
func (c *Ctx) Text() string {
	text, _ := c.text()
	return text
}

func (c *Ctx) text() (string, bool) {
	c.textOnce.Do(func() { c.textVal, c.nicknamed = c.computeText() })
	return c.textVal, c.nicknamed
}

func (c *Ctx) computeText() (text string, nicknamed bool) {
	m, ok := event.MessageOf(c.ev)
	if !ok {
		return "", false
	}
	text = m.Content
	if me, ok := botMention(c.ev); ok {
		tag := me.Tag()
		var b strings.Builder
		for {
			i := strings.Index(text, tag)
			if i < 0 {
				break
			}
			b.WriteString(text[:i])
			text = text[i+len(tag):]
			if strings.HasSuffix(b.String(), " ") && strings.HasPrefix(text, " ") {
				text = text[1:]
			}
		}
		b.WriteString(text)
		text = b.String()
	}
	text = strings.TrimSpace(text)
	if rest, ok := cutNickname(text, c.bot.cfg.nicknames); ok {
		return strings.TrimSpace(rest), true
	}
	return text, false
}

func cutNickname(text string, names []string) (string, bool) {
	for _, name := range names {
		rest, ok := strings.CutPrefix(text, name)
		if !ok {
			continue
		}
		r, size := utf8.DecodeRuneInString(rest)
		if rest == "" || unicode.IsSpace(r) || strings.ContainsRune(",，:：", r) {
			return rest[size:], true
		}
	}
	return "", false
}

// PlainText 返回 [Ctx.Text] 去掉所有 @ 标记和 QQ 表情标记并裁剪首尾空白后的文字，非消息事件返回空字符串。
func (c *Ctx) PlainText() string {
	text := c.Text()
	mentions, faces := event.MentionTags(text), event.Faces(text)
	var b strings.Builder
	for len(mentions) > 0 || len(faces) > 0 {
		var tag string
		if len(faces) == 0 || len(mentions) > 0 && strings.Index(text, mentions[0]) < strings.Index(text, faces[0].Raw) {
			tag, mentions = mentions[0], mentions[1:]
		} else {
			tag, faces = faces[0].Raw, faces[1:]
		}
		i := strings.Index(text, tag)
		if i < 0 {
			// 两种标记有重叠时，被前一个标记带走的标记已不在 text 里。
			continue
		}
		b.WriteString(text[:i])
		text = text[i+len(tag):]
		if strings.HasSuffix(b.String(), " ") && strings.HasPrefix(text, " ") {
			text = text[1:]
		}
	}
	b.WriteString(text)
	return strings.TrimSpace(b.String())
}

// IsToMe 报告当前事件是不是对机器人说的消息，包括单聊消息、[event.GroupAtMessage]、@ 了机器人的 [event.GroupMessage]，以及以 [WithNicknames] 昵称开头的消息。
func (c *Ctx) IsToMe() bool {
	switch c.ev.(type) {
	case *event.C2CMessage, *event.GroupAtMessage:
		return true
	}
	if _, ok := botMention(c.ev); ok {
		return true
	}
	_, nicknamed := c.text()
	return nicknamed
}

// MentionedMembers 返回群消息 Mentions 里被 @ 的群成员（排除机器人自己和 @ 全体成员），非群消息返回 nil。
// [event.GroupAtMessage] 的 Mentions 可能为空，见其说明。
func (c *Ctx) MentionedMembers() []event.Mention {
	var members []event.Mention
	for _, m := range event.MentionsOf(c.ev) {
		if !m.IsYou && m.Scope != "all" {
			members = append(members, m)
		}
	}
	return members
}

func botMention(ev event.Event) (event.Mention, bool) {
	if m, ok := ev.(*event.GroupMessage); ok {
		for _, mention := range m.Mentions {
			if mention.IsYou && mention.Scope != "all" {
				return mention, true
			}
		}
	}
	return event.Mention{}, false
}

// Route 返回当前命中的路由，未命中路由时返回零值。
// 命中多条路由时各自返回对应的路由，事件级中间件在 next 返回后拿到最后执行的路由（排除返回 [SkipRoute] 的路由）。
func (c *Ctx) Route() Route {
	if r := c.matched.Load(); r != nil {
		return *r
	}
	return Route{}
}

// API 返回这个 Bot 使用的 OpenAPI 客户端。
func (c *Ctx) API() *api.Client { return c.bot.api }

// Store 返回处理这个事件的 Bot 的应用 Store 区域，见 [Bot.Store]。
func (c *Ctx) Store() store.Store { return c.bot.appStore }

// Logger 返回已附加 appid、session、event_id 和 event_type 属性的 slog.Logger。
func (c *Ctx) Logger() *slog.Logger {
	s := c.eventState
	s.loggerOnce.Do(func() {
		s.logger = s.bot.cfg.logger.With("appid", s.bot.appID, "session", s.session, "event_id", s.ev.ID(), "event_type", s.ev.Type())
	})
	return s.logger
}

func defaultSession(ev event.Event, origin event.Origin, hasOrigin bool) string {
	switch {
	case !hasOrigin:
		if id := ev.ID(); id != "" {
			return "e:" + id
		}
		return "e:" + rand.Text()
	case origin.GroupOpenID != "" && origin.MemberOpenID != "":
		return "g:" + origin.GroupOpenID + ":" + origin.MemberOpenID
	case origin.GroupOpenID != "":
		return "g:" + origin.GroupOpenID
	}
	return "u:" + origin.UserOpenID
}
