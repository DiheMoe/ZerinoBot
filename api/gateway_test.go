package api

import (
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestGatewayBot(t *testing.T) {
	remaining := 999
	// 官方文档示例漏了 "url": 键，golden 文件已补齐。
	c, f := okClient(golden(t, "gateway_bot.get.json"))
	got, err := c.GatewayBot(t.Context())
	want := GatewayBot{
		URL:               "wss://api.bot.qq.com/websocket/",
		Shards:            9,
		SessionStartLimit: SessionStartLimit{Total: 1000, Remaining: &remaining, ResetAfter: 4 * time.Hour, MaxConcurrency: 1},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("GatewayBot = %+v, %v\nwant %+v", got, err, want)
	}
	wantReqs := []recorded{{method: http.MethodGet, url: testBaseURL + "/gateway/bot", auth: "QQBot tok"}}
	if reqs := f.apiRequests(); !slices.Equal(reqs, wantReqs) {
		t.Fatalf("requests = %+v\nwant %+v", reqs, wantReqs)
	}
}
