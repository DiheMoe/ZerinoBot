package message

import (
	"errors"
	"fmt"
	"io"
	"time"
)

// ErrInvalid 表示消息或富媒体未通过本地校验。
var ErrInvalid = errors.New("message: invalid")

// MediaKind 是富媒体种类。
type MediaKind int

// 富媒体种类常量，与平台 file_type 一致。
const (
	KindImage MediaKind = 1 // 图片（png、jpg）
	KindVideo MediaKind = 2 // 视频（mp4）
	KindVoice MediaKind = 3 // 语音
	KindFile  MediaKind = 4 // 文件
)

// Message 是一条待发送的消息，Content、Markdown、Media、Card、Typing 须恰好设置其一。
// Keyboard 和 ForceVerifyImage 仅可与 Markdown 搭配。
type Message struct {
	Content          string
	Markdown         string
	Media            *Media
	Card             *CardContent
	Typing           time.Duration // 见 [Typing]
	Keyboard         *Keyboard
	ForceVerifyImage bool   // 为 true 时平台转存 Markdown 图片失败直接返回错误码 40034141
	Reference        string // 引用回复索引，见 [Message.WithReference]
}

// CardContent 是图文卡片内容，四个字段均必填（标题限 50 字、链接须为 https 等由平台校验）。
type CardContent struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	URL         string `json:"url"`
	PicURL      string `json:"pic_url"`
}

// Media 是待上传或已上传的富媒体，FileInfo 为空时 Kind 必填且 URL、Data、Reader 须恰好设置其一。
type Media struct {
	Kind     MediaKind
	URL      string      // 须以 http 开头
	Data     []byte      // 直接上传内容，平台限 5 MB（超限返回 500/850012）
	Reader   io.ReaderAt // 分片上传源，见 [MediaReader]
	Size     int64       // 配合 Reader 使用，须大于 0
	FileName string      // 使用 Data 或 Reader 时必填
	FileInfo string      // 已上传文件标识，设置后忽略其他来源字段
}

// Validate 校验 m 是否满足 [Media] 规则，不满足时返回包装了 [ErrInvalid] 的错误。
func (m *Media) Validate() error {
	if m.FileInfo != "" {
		return nil
	}
	sources := 0
	for _, set := range []bool{m.URL != "", len(m.Data) > 0, m.Reader != nil} {
		if set {
			sources++
		}
	}
	switch {
	case m.Kind == 0:
		return fmt.Errorf("%w: media kind is not set", ErrInvalid)
	case sources != 1:
		return fmt.Errorf("%w: media that has not been uploaded needs exactly one of url, data and reader", ErrInvalid)
	case m.Reader == nil && m.Size != 0:
		return fmt.Errorf("%w: media size is only used with a reader", ErrInvalid)
	case m.Reader != nil && m.Size <= 0:
		return fmt.Errorf("%w: media reader needs a positive size", ErrInvalid)
	case (len(m.Data) > 0 || m.Reader != nil) && m.FileName == "":
		return fmt.Errorf("%w: media data and readers need a file name", ErrInvalid)
	}
	return nil
}

// Text 返回一条文本消息。
// 机器人为群管理员时勿原样拼接用户输入，以免触发 [AtEveryone] 标签（依据官方文档，没有实测过）。
func Text(s string) *Message { return &Message{Content: s} }

// Markdown 返回一条 Markdown 消息，勿原样拼接用户输入以免触发 [AtUser] 等标签。
func Markdown(content string) *Message { return &Message{Markdown: content} }

// Image 返回一条图片消息，平台从 url 下载图片。
func Image(url string) *Message { return MediaURL(KindImage, url) }

// ImageData 返回一条图片消息，图片内容为 data，文件名为 name。
func ImageData(name string, data []byte) *Message { return MediaData(KindImage, name, data) }

// MediaURL 返回一条从 url 下载的富媒体消息。
func MediaURL(kind MediaKind, url string) *Message {
	return &Message{Media: &Media{Kind: kind, URL: url}}
}

// MediaData 返回一条内存字节富媒体消息。
func MediaData(kind MediaKind, name string, data []byte) *Message {
	return &Message{Media: &Media{Kind: kind, Data: data, FileName: name}}
}

// MediaReader 返回一条通过分片上传发送的富媒体消息，发送完成前 r 须保持可读且内容不变。
// 上传大文件可能受事件处理时限限制，见 [github.com/DiheMoe/ZerinoBot.WithHandlerTimeout]。
func MediaReader(kind MediaKind, name string, r io.ReaderAt, size int64) *Message {
	return &Message{Media: &Media{Kind: kind, Reader: r, Size: size, FileName: name}}
}

// Uploaded 返回一条使用已上传 file_info 的富媒体消息。
func Uploaded(fileInfo string) *Message {
	return &Message{Media: &Media{FileInfo: fileInfo}}
}

// Card 返回一条图文卡片消息，群内部分图片域名会被平台以 40034141 拒绝。
func Card(c CardContent) *Message { return &Message{Card: &c} }

// Typing 返回一条单聊“正在输入”通知，d 按整秒截断且须不少于 1 秒（文档限 60 秒，群聊返回 40034033）。
// 平台响应无消息 ID，发送返回的 [github.com/DiheMoe/ZerinoBot/api.SentMessage] 为零值。
func Typing(d time.Duration) *Message { return &Message{Typing: d} }

// WithKeyboard 为 m 设置按钮键盘并返回 m。
func (m *Message) WithKeyboard(k *Keyboard) *Message {
	m.Keyboard = k
	return m
}

// WithReference 为 m 设置引用回复索引（REFIDX_ 开头，取自 MessageScene.MsgIdx() 或 SentMessage.MsgIdx）并返回 m。
func (m *Message) WithReference(idx string) *Message {
	m.Reference = idx
	return m
}

// Validate 校验 m 的字段组合是否合法，m 为 nil 或不合法时返回包装了 [ErrInvalid] 的错误。
func (m *Message) Validate() error {
	if m == nil {
		return fmt.Errorf("%w: message is nil", ErrInvalid)
	}
	set := 0
	for _, ok := range []bool{m.Content != "", m.Markdown != "", m.Media != nil, m.Card != nil, m.Typing != 0} {
		if ok {
			set++
		}
	}
	switch {
	case set == 0:
		return fmt.Errorf("%w: message is empty", ErrInvalid)
	case set > 1:
		return fmt.Errorf("%w: only one of content, markdown, media, card and typing can be set", ErrInvalid)
	case m.Keyboard != nil && m.Markdown == "":
		return fmt.Errorf("%w: keyboard requires markdown", ErrInvalid)
	case m.Keyboard != nil && (m.Keyboard.TemplateID != "") == (len(m.Keyboard.Rows) > 0):
		return fmt.Errorf("%w: keyboard needs exactly one of a template id and rows", ErrInvalid)
	case m.ForceVerifyImage && m.Markdown == "":
		return fmt.Errorf("%w: force verify image requires markdown", ErrInvalid)
	case m.Media != nil:
		return m.Media.Validate()
	case m.Card != nil:
		if c := m.Card; c.Title == "" || c.Description == "" || c.URL == "" || c.PicURL == "" {
			return fmt.Errorf("%w: card needs a title, a description, a url and a picture url", ErrInvalid)
		}
	case m.Typing != 0 && m.Typing < time.Second:
		return fmt.Errorf("%w: typing must last at least one second", ErrInvalid)
	}
	return nil
}
