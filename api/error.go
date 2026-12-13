package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

var (
	// ErrRateLimited 表示触发平台频控（HTTP 429 或错误码 40034100），可用 errors.As 取出 [*Error] 查看 RetryAfter。
	ErrRateLimited = errors.New("api: rate limited")
	// ErrUnauthorized 表示 access token 无效（HTTP 401）。
	ErrUnauthorized = errors.New("api: unauthorized")
	// ErrPassiveWindowClosed 表示被动回复超出时间或次数窗口（错误码 40034005、40034026 或 40034128）。
	// 带 MsgID 的回复自动重试时，若前一次已发出而重试被拒，改发主动消息存在极小概率重复。
	ErrPassiveWindowClosed = errors.New("api: passive reply window closed")
	// ErrInvalid 表示本地参数校验失败，消息或富媒体不合法时同时满足 errors.Is(err, message.ErrInvalid)。
	ErrInvalid = errors.New("api: invalid argument")
)

const codeProactiveRateLimited = 40034100

const (
	codeMsgIDExpired   = 40034005
	codeEventIDExpired = 40034026
	codeReplyLimited   = 40034128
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

// Is 让 errors.Is 可以用 [ErrRateLimited]、[ErrUnauthorized] 和 [ErrPassiveWindowClosed] 判断 e。
func (e *Error) Is(target error) bool {
	switch target {
	case ErrRateLimited:
		return e.HTTPStatus == http.StatusTooManyRequests || e.Code == codeProactiveRateLimited
	case ErrUnauthorized:
		return e.HTTPStatus == http.StatusUnauthorized
	case ErrPassiveWindowClosed:
		return e.Code == codeMsgIDExpired || e.Code == codeEventIDExpired || e.Code == codeReplyLimited
	}
	return false
}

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
