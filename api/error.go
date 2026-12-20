package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/DiheMoe/ZerinoBot/message"
)

var (
	// ErrRateLimited 表示触发平台频控（HTTP 429 或错误码 40034100），可用 errors.As 取出 [*Error] 查看 RetryAfter。
	ErrRateLimited = errors.New("api: rate limited")
	// ErrUnauthorized 表示 access token 无效（HTTP 401）。
	ErrUnauthorized = errors.New("api: unauthorized")
	// ErrPassiveWindowClosed 表示被动回复超出时间或次数窗口（错误码 40034005、40034026 或 40034128）。
	ErrPassiveWindowClosed = errors.New("api: passive reply window closed")
	// ErrDuplicateMsgSeq 表示同一条消息上的 msg_seq 已经用过（错误码 40054005），平台丢弃了这次请求。
	// 带 MsgID 的回复自动重试时收到它，按前一次尝试已经送达处理，返回成功。
	// 第一次请求就收到它时返回这个错误，[Rejected] 返回 true，因为这次请求没有生效。
	// 但用过这个序号的那次请求已经送达，它可能是调用方自己早先发的同一条，也可能是别的调用方发的另一条，框架分不出来。
	ErrDuplicateMsgSeq = errors.New("api: duplicate msg_seq")
	// ErrInvalid 表示本地参数校验失败，消息或富媒体不合法时同时满足 errors.Is(err, message.ErrInvalid)。
	ErrInvalid = errors.New("api: invalid argument")
)

const codeProactiveRateLimited = 40034100

const (
	codeMsgIDExpired    = 40034005
	codeEventIDExpired  = 40034026
	codeReplyLimited    = 40034128
	codeDuplicateMsgSeq = 40054005
)

// Error 是平台返回的错误响应。
type Error struct {
	HTTPStatus int
	Code       int // 优先取 err_code，否则取 code
	Message    string
	TraceID    string
	RetryAfter time.Duration
}

// Error 返回包含 HTTP 状态码、错误码、错误信息和 trace ID 的描述。
func (e *Error) Error() string {
	s := fmt.Sprintf("api: http %d", e.HTTPStatus)
	if e.Code != 0 {
		s += fmt.Sprintf(", code %d", e.Code)
	}
	s += ": " + e.Message
	if e.TraceID != "" {
		s += " (trace " + e.TraceID + ")"
	}
	return s
}

// Is 让 errors.Is 可以用 [ErrRateLimited]、[ErrUnauthorized]、[ErrPassiveWindowClosed] 和 [ErrDuplicateMsgSeq] 判断 e。
func (e *Error) Is(target error) bool {
	switch target {
	case ErrRateLimited:
		return e.HTTPStatus == http.StatusTooManyRequests || e.Code == codeProactiveRateLimited
	case ErrUnauthorized:
		return e.HTTPStatus == http.StatusUnauthorized
	case ErrPassiveWindowClosed:
		return e.Code == codeMsgIDExpired || e.Code == codeEventIDExpired || e.Code == codeReplyLimited
	case ErrDuplicateMsgSeq:
		return e.Code == codeDuplicateMsgSeq
	}
	return false
}

// Rejected 报告 err 是否说明请求确定没有生效，也就是本地校验没通过，或者平台明确拒绝了请求（4xx 响应）。
// 本地校验没通过指 err 满足 errors.Is 判断 [ErrInvalid] 或 [message.ErrInvalid]。
// 别的包在发出请求以前就失败时 Rejected 认不出来，返回 false，例如 zerino 包发现聊天为空。
// 网络错误、超时和 5xx 时请求可能已经生效，返回 false。
// 带 MsgID 的回复自动重试以后才被拒绝的，例如超出回复次数，前一次尝试可能已经发出，同样返回 false。
// 它只说明请求有没有生效，被拒以后怎么办由调用方决定，例如被频控（[ErrRateLimited]）时可以按 [Error] 的 RetryAfter 等一会儿再发。
func Rejected(err error) bool {
	if _, ok := errors.AsType[maybeSentError](err); ok {
		return false
	}
	if errors.Is(err, ErrInvalid) || errors.Is(err, message.ErrInvalid) {
		return true
	}
	e, ok := errors.AsType[*Error](err)
	return ok && e.HTTPStatus >= 400 && e.HTTPStatus < 500
}

// maybeSentError 包装带 MsgID 的回复重试以后仍然失败的错误。
// 只有结果不确定的错误才会重试，所以之前的某次尝试可能已经生效。
type maybeSentError struct{ error }

func (e maybeSentError) Error() string {
	return e.error.Error() + " (an earlier attempt may have taken effect)"
}

func (e maybeSentError) Unwrap() error { return e.error }

func parseError(resp *http.Response, data []byte) error {
	e := &Error{HTTPStatus: resp.StatusCode}
	var body struct {
		Code    int    `json:"code"`
		ErrCode int    `json:"err_code"`
		Message string `json:"message"`
		TraceID string `json:"trace_id"`
	}
	if json.Unmarshal(data, &body) == nil {
		e.Code = body.ErrCode
		if e.Code == 0 {
			e.Code = body.Code
		}
		e.Message = body.Message
		e.TraceID = body.TraceID
	}
	if e.Message == "" {
		e.Message = http.StatusText(resp.StatusCode)
	}
	e.RetryAfter = retryAfter(resp.Header.Get("Retry-After"))
	return e
}

// retryAfter 解析 Retry-After 头，它可以是秒数或 HTTP 日期，无法解析或已过时返回 0。
func retryAfter(v string) time.Duration {
	if s, err := strconv.ParseInt(v, 10, 64); err == nil {
		return durationOf(s, time.Second)
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(time.Until(t), 0)
	}
	return 0
}
