package api

import (
	"context"
	"fmt"
	"time"
)

// GatewayBot 是带网关分片的 WebSocket 接入点信息。
type GatewayBot struct {
	URL               string
	Shards            int // 平台建议的网关分片数
	SessionStartLimit SessionStartLimit
}

// SessionStartLimit 是创建网关会话的配额限制。
// 仅成功收到 READY 的 Identify 消耗 Remaining，Remaining 为 nil 表示响应未返回该字段。
type SessionStartLimit struct {
	Total          int           // 每 24 小时配额
	Remaining      *int          // 剩余配额
	ResetAfter     time.Duration // 距配额重置的剩余时间
	MaxConcurrency int           // 每 5 秒并发上限
}

// GatewayBot 获取 WebSocket 网关接入点与配额信息，对应 GET /gateway/bot。
func (c *Client) GatewayBot(ctx context.Context) (GatewayBot, error) {
	const route = "GET /gateway/bot"
	w, err := callJSON[struct {
		URL               string `json:"url"`
		Shards            int    `json:"shards"`
		SessionStartLimit struct {
			Total          int   `json:"total"`
			Remaining      *int  `json:"remaining"`
			ResetAfter     int64 `json:"reset_after"`
			MaxConcurrency int   `json:"max_concurrency"`
		} `json:"session_start_limit"`
	}](ctx, c, nil, route)
	if err != nil {
		return GatewayBot{}, err
	}
	if w.URL == "" {
		return GatewayBot{}, fmt.Errorf("api: %s: response has no url", route)
	}
	l := w.SessionStartLimit
	return GatewayBot{
		URL:    w.URL,
		Shards: w.Shards,
		SessionStartLimit: SessionStartLimit{
			Total:          l.Total,
			Remaining:      l.Remaining,
			ResetAfter:     durationOf(l.ResetAfter, time.Millisecond),
			MaxConcurrency: l.MaxConcurrency,
		},
	}, nil
}
