package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DiheMoe/ZerinoBot/message"
)

func TestRetryReturnsLastErrorWhenCtxEndsDuringTheWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		serverError := &Error{HTTPStatus: http.StatusBadGateway}
		calls := 0
		start := time.Now()
		err := retry(ctx, 3, func(int) error {
			calls++
			return serverError
		})
		if err != serverError || calls != 1 || time.Since(start) != 100*time.Millisecond {
			t.Fatalf("retry = %v after %d calls and %v, want the error of the only call after 100ms", err, calls, time.Since(start))
		}
	})
}

func TestPassiveReplyRetry(t *testing.T) {
	sent := func() *http.Response { return respond(http.StatusOK, `{"id":"sent-1"}`) }
	badGateway := func() *http.Response { return respond(http.StatusBadGateway, ``) }
	duplicateSeq := func() *http.Response {
		return respond(http.StatusBadRequest, `{"err_code":40054005,"message":"消息被去重，请检查请求msgseq"}`)
	}
	replyLimited := func() *http.Response {
		return respond(http.StatusBadRequest, `{"err_code":40034128,"message":"被动回复次数超限"}`)
	}
	byMsgID := MessageRequest{Message: message.Text("hi"), MsgID: "m1", MsgSeq: 1}
	byEventID := MessageRequest{Message: message.Text("hi"), EventID: "e1", MsgSeq: 1}
	active := MessageRequest{Message: message.Text("hi")}

	tests := []struct {
		name       string
		req        MessageRequest
		responses  []func() *http.Response // 平台依次对每个请求的响应
		wantID     string
		wantStatus int             // 返回的 *Error 的 HTTP 状态码。为 0 表示不返回错误
		wantIs     error           // 返回的错误还须满足 errors.Is
		rejected   bool            // Rejected 对返回的错误的结果
		wantGaps   []time.Duration // 相邻两个请求之间的间隔
	}{
		{
			name:       "server errors then success",
			req:        byMsgID,
			responses:  []func() *http.Response{badGateway, badGateway, sent},
			wantID:     "sent-1",
			wantStatus: 0,
			wantGaps:   []time.Duration{500 * time.Millisecond, time.Second},
		},
		{
			name:       "duplicate msg_seq on a retry means the message was sent",
			req:        byMsgID,
			responses:  []func() *http.Response{badGateway, duplicateSeq},
			wantID:     "",
			wantStatus: 0,
			wantGaps:   []time.Duration{500 * time.Millisecond},
		},
		{
			name:       "duplicate msg_seq on the first attempt is an error",
			req:        byMsgID,
			responses:  []func() *http.Response{duplicateSeq},
			wantID:     "",
			wantStatus: http.StatusBadRequest,
			wantIs:     ErrDuplicateMsgSeq,
			rejected:   true,
			wantGaps:   nil,
		},
		{
			name:       "refused on the first attempt",
			req:        byMsgID,
			responses:  []func() *http.Response{replyLimited},
			wantID:     "",
			wantStatus: http.StatusBadRequest,
			wantIs:     ErrPassiveWindowClosed,
			rejected:   true,
			wantGaps:   nil,
		},
		{
			name:       "refused after an attempt that may have been sent",
			req:        byMsgID,
			responses:  []func() *http.Response{badGateway, replyLimited},
			wantID:     "",
			wantStatus: http.StatusBadRequest,
			wantIs:     ErrPassiveWindowClosed,
			rejected:   false,
			wantGaps:   []time.Duration{500 * time.Millisecond},
		},
		{
			name:       "replies by event_id are not retried",
			req:        byEventID,
			responses:  []func() *http.Response{badGateway},
			wantID:     "",
			wantStatus: http.StatusBadGateway,
			wantGaps:   nil,
		},
		{
			name:       "active messages are not retried",
			req:        active,
			responses:  []func() *http.Response{badGateway},
			wantID:     "",
			wantStatus: http.StatusBadGateway,
			wantGaps:   nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var mu sync.Mutex
				var times []time.Time
				c, f := newTestClient(tokenOK(func(*http.Request, string) *http.Response {
					mu.Lock()
					defer mu.Unlock()
					times = append(times, time.Now())
					if len(times) > len(tt.responses) {
						return respond(http.StatusTeapot, `{"message":"unexpected request"}`)
					}
					return tt.responses[len(times)-1]()
				}))
				got, err := c.SendGroupMessage(t.Context(), "g1", tt.req)
				if tt.wantStatus == 0 && err != nil {
					t.Fatalf("SendGroupMessage error = %v, want nil", err)
				}
				var apiErr *Error
				if tt.wantStatus != 0 && (!errors.As(err, &apiErr) || apiErr.HTTPStatus != tt.wantStatus) {
					t.Fatalf("SendGroupMessage error = %v, want *Error with HTTP %d", err, tt.wantStatus)
				}
				if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
					t.Errorf("SendGroupMessage error = %v, want one matching %v", err, tt.wantIs)
				}
				if got := Rejected(err); got != tt.rejected {
					t.Errorf("Rejected(%v) = %v, want %v", err, got, tt.rejected)
				}
				if got.ID != tt.wantID {
					t.Errorf("SentMessage.ID = %q, want %q", got.ID, tt.wantID)
				}
				if tt.wantID == "" && (!got.Timestamp.IsZero() || got.MsgIdx != "") {
					t.Errorf("SentMessage = %+v, want Timestamp and MsgIdx to be empty", got)
				}
				reqs := f.apiRequests()
				if len(reqs) != len(tt.responses) {
					t.Fatalf("%d API requests, want %d", len(reqs), len(tt.responses))
				}
				for _, r := range reqs {
					if r.body != reqs[0].body {
						t.Fatalf("retried request body = %s, want the same body as the first request %s", r.body, reqs[0].body)
					}
				}
				var gaps []time.Duration
				for i := 1; i < len(times); i++ {
					gaps = append(gaps, times[i].Sub(times[i-1]))
				}
				if !slices.Equal(gaps, tt.wantGaps) {
					t.Fatalf("gaps between requests = %v, want %v", gaps, tt.wantGaps)
				}
			})
		})
	}
}
