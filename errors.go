package zerino

import (
	"errors"

	"github.com/DiheMoe/ZerinoBot/api"
)

var (
	// ErrPassiveWindowClosed 表示被动回复超出平台的时间或次数限制，可改用 [Ctx.SendProactive]，详见 [api.ErrPassiveWindowClosed]。
	ErrPassiveWindowClosed = api.ErrPassiveWindowClosed

	// ErrNotReplyable 表示当前事件不能被动回复。
	ErrNotReplyable = errors.New("zerino: event cannot be replied to")

	// ErrNoChat 表示缺少发送主动消息的目标群或单聊。
	ErrNoChat = errors.New("zerino: no group or user to send to")

	// ErrNotInteraction 表示当前事件不是交互事件。
	ErrNotInteraction = errors.New("zerino: event is not an interaction")

	// ErrAlreadyResponded 表示当前交互已经回应过。
	ErrAlreadyResponded = errors.New("zerino: interaction already responded")

	// ErrPanic 表示 handler 发生 panic，错误文本包含 panic 值和调用栈。
	ErrPanic = errors.New("zerino: handler panicked")

	// ErrUnknownApp 表示 Manager 中没有对应 AppID 的 Bot。
	ErrUnknownApp = errors.New("zerino: unknown app")

	// ErrDuplicateApp 表示 Manager 中已存在相同 AppID 的 Bot。
	ErrDuplicateApp = errors.New("zerino: duplicate app")

	// ErrDuplicatePlugin 表示 Bot 上已安装同名插件。
	ErrDuplicatePlugin = errors.New("zerino: duplicate plugin")

	// ErrPluginNotInstalled 表示该插件未安装在 Bot 上。
	ErrPluginNotInstalled = errors.New("zerino: plugin not installed")

	// ErrOverloaded 表示事件排队已达上限。
	ErrOverloaded = errors.New("zerino: overloaded")

	// ErrAlreadyRunning 表示 Bot 或 Manager 已在运行。
	ErrAlreadyRunning = errors.New("zerino: already running")

	// ErrNotRunning 表示 Bot 未在运行，仅由 [Bot.Dispatch] 返回。
	ErrNotRunning = errors.New("zerino: not running")

	// ErrStopped 表示 Bot 或 Manager 已关停或启动失败，[Bot.Install] 和 [Bot.Uninstall] 遇到正在关停的 Bot 时也返回此错误。
	ErrStopped = errors.New("zerino: stopped")

	// ErrLifecycleBusy 表示等待同一 Bot 或 Manager 的其他生命周期操作超时，或在生命周期钩子中重入调用，见 [Bot] 和 [Manager]。
	ErrLifecycleBusy = errors.New("zerino: lifecycle busy")
)
