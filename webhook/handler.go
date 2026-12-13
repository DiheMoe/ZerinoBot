package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/event"
)

// App 是接收验签后事件推送的机器人接口，[zerino.Bot] 实现了它，实现须并发安全。
type App interface {
	// AppID 返回机器人的 AppID。
	AppID() string

	// API 返回用于验签和响应签名的 OpenAPI 客户端，不能返回 nil。
	API() *api.Client

	// Logger 返回记录请求日志的 logger，见 [WithLogger]。
	Logger() *slog.Logger

	// Dispatch 接收事件推送，须在平台 3 秒 ack 时限内返回（ctx 在响应后即取消）。
	// 返回匹配 [zerino.ErrNotRunning] 或 [zerino.ErrOverloaded] 的错误时响应 503，其余错误响应 500。
	// 同一事件可能被重推或在 [WithMaxSkew] 内被重放，实现须自行去重。
	Dispatch(ctx context.Context, p *event.Payload) error
}

const (
	defaultMaxBodySize = 1 << 20
	defaultMaxSkew     = 10 * time.Minute
)

const bodyReadTimeout = 10 * time.Second

const maxLoggedAppIDBytes = 32

// Option 修改 [NewHandler] 和 [NewMultiHandler] 的配置。
type Option func(*handler)

// WithMaxBodySize 设置请求体上限（默认 1 MB），n 小于等于 0 时 panic。
func WithMaxBodySize(n int64) Option {
	if n <= 0 {
		panic("webhook: max body size must be positive")
	}
	return func(h *handler) { h.maxBodySize = n }
}

// WithMaxSkew 设置签名时间戳允许的最大时钟偏差（默认 10 分钟），0 表示跳过检查，负值 panic。
// 时间戳早于或晚于本地时间都允许，同一请求在本地时钟上前后共 2d 内都能通过检查，因此 d 须小于 Bot 25 分钟去重窗口的一半。
func WithMaxSkew(d time.Duration) Option {
	if d < 0 {
		panic("webhook: max skew must not be negative")
	}
	return func(h *handler) { h.maxSkew = d }
}

// WithLogger 覆盖请求日志使用的 slog.Logger，默认使用所属 App 的 Logger。
func WithLogger(l *slog.Logger) Option {
	return func(h *handler) { h.logger = l }
}

type handler struct {
	find        func(appID string) (App, bool)
	maxBodySize int64
	maxSkew     time.Duration
	logger      *slog.Logger
}

// NewHandler 返回接收单个机器人回调的并发安全 http.Handler，app 为 nil 时 panic。
// 校验 X-Bot-Appid（不符返回 404）与 Ed25519 签名（失败返回 401），读请求体限时 10 秒（超时返回 408），http.Server 需自行设置 ReadHeaderTimeout。
func NewHandler(app App, opts ...Option) http.Handler {
	if app == nil {
		panic("webhook: nil app")
	}
	appID := app.AppID()
	return newHandler(func(id string) (App, bool) { return app, id == appID }, opts)
}

// NewMultiHandler 返回接收多机器人回调的 http.Handler，通过 find 按 X-Bot-Appid 查找 App（如 webhook.NewMultiHandler(m.Bot)），find 为 nil 时 panic。
// find 在验签前被并发调用，应仅在内存中查找，其余规则同 [NewHandler]。
func NewMultiHandler[A App](find func(appID string) (A, bool), opts ...Option) http.Handler {
	if find == nil {
		panic("webhook: nil find")
	}
	return newHandler(func(id string) (App, bool) {
		app, ok := find(id)
		if !ok {
			return nil, false
		}
		return app, true
	}, opts)
}

func newHandler(find func(appID string) (App, bool), opts []Option) *handler {
	h := &handler{
		find:        find,
		maxBodySize: defaultMaxBodySize,
		maxSkew:     defaultMaxSkew,
	}
	for _, o := range opts {
		o(h)
	}
	return h
}

var ackBody = []byte(`{"op":12}`)

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(bodyReadTimeout))
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	appID := r.Header.Get("X-Bot-Appid")
	app, ok := h.find(appID)
	if !ok {
		h.loggerOf(app).WarnContext(ctx, "webhook request for unknown app", "appid", appID[:min(len(appID), maxLoggedAppIDBytes)])
		http.Error(w, "unknown app", http.StatusNotFound)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.maxBodySize))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			http.Error(w, "read request body timed out", http.StatusRequestTimeout)
			return
		}
		http.Error(w, "read request body failed", http.StatusBadRequest)
		return
	}
	ts := r.Header.Get("X-Signature-Timestamp")
	if ts == "" || !app.API().VerifySignature(ts, body, r.Header.Get("X-Signature-Ed25519")) {
		h.loggerOf(app).WarnContext(ctx, "webhook signature rejected", "appid", app.AppID())
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}
	var p event.Payload
	if json.Unmarshal(body, &p) != nil {
		http.Error(w, "invalid payload", http.StatusBadRequest)
		return
	}
	// 地址验证请求跳过时间戳检查，重放仅返回平台已收过的签名。
	if p.Op == event.OpValidation {
		h.answerValidation(ctx, w, app, &p)
		return
	}
	if err := h.checkTimestamp(ts); err != nil {
		h.loggerOf(app).WarnContext(ctx, "webhook signature timestamp out of range", "appid", app.AppID(), "err", err)
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}
	if p.Op != event.OpDispatch {
		h.loggerOf(app).WarnContext(ctx, "webhook payload is not an event", "appid", app.AppID(), "op", p.Op)
		http.Error(w, "unsupported payload", http.StatusBadRequest)
		return
	}
	err = app.Dispatch(ctx, &p)
	switch {
	case err == nil:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(ackBody)
	case errors.Is(err, zerino.ErrNotRunning), errors.Is(err, zerino.ErrOverloaded):
		h.loggerOf(app).WarnContext(ctx, "webhook event not accepted", "appid", app.AppID(), "err", err)
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
	default:
		h.loggerOf(app).ErrorContext(ctx, "dispatch webhook event", "appid", app.AppID(), "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func (h *handler) loggerOf(app App) *slog.Logger {
	if h.logger != nil {
		return h.logger
	}
	if app != nil {
		if l := app.Logger(); l != nil {
			return l
		}
	}
	return slog.Default()
}

func (h *handler) answerValidation(ctx context.Context, w http.ResponseWriter, app App, p *event.Payload) {
	var d struct {
		PlainToken string `json:"plain_token"`
		EventTS    string `json:"event_ts"`
	}
	if json.Unmarshal(p.Data, &d) != nil || d.PlainToken == "" || d.EventTS == "" {
		h.loggerOf(app).WarnContext(ctx, "webhook validation request rejected", "appid", app.AppID())
		http.Error(w, "invalid validation request", http.StatusBadRequest)
		return
	}
	resp := struct {
		PlainToken string `json:"plain_token"`
		Signature  string `json:"signature"`
	}{d.PlainToken, app.API().Sign(d.EventTS, []byte(d.PlainToken))}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// 非数字 ts 可能是从请求体挪来的消息内容（因签名覆盖 ts+body），不可回显进日志。
func (h *handler) checkTimestamp(ts string) error {
	if h.maxSkew == 0 {
		return nil
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return errors.New("webhook: signature timestamp is not a number")
	}
	signedAt, now := time.Unix(sec, 0), time.Now()
	if skew := now.Sub(signedAt); skew > h.maxSkew || skew < -h.maxSkew {
		return fmt.Errorf("webhook: signature timestamp %s differs from local time %s by more than %v",
			signedAt.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339), h.maxSkew)
	}
	return nil
}
