//go:build live

// 运行前设置 QQ_APP_ID 和 QQ_APP_SECRET，可选 QQ_USER_OPENID 和 QQ_GROUP_OPENID：
//
//	go test -tags live -run Live -v ./api/

package api_test

import (
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DiheMoe/ZerinoBot/api"
)

// 结束时关闭空闲连接，避免 goleak 误报。
func liveClient(t *testing.T) *api.Client {
	t.Helper()
	appID, secret := os.Getenv("QQ_APP_ID"), os.Getenv("QQ_APP_SECRET")
	if appID == "" || secret == "" {
		t.Skip("set QQ_APP_ID and QQ_APP_SECRET to run live tests")
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	t.Cleanup(tr.CloseIdleConnections)
	return api.NewClient(appID, secret, api.WithHTTPClient(&http.Client{Transport: tr, Timeout: 30 * time.Second}))
}

func TestLiveBotInfo(t *testing.T) {
	c := liveClient(t)
	info, err := c.BotInfo(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if info.ID == "" || info.Username == "" {
		t.Fatalf("BotInfo = %+v, want an ID and a username", info)
	}
	t.Logf("BotInfo = %+v", info)
	var raw map[string]any
	if err := c.Do(t.Context(), http.MethodGet, "/users/@me", nil, &raw); err != nil {
		t.Fatal(err)
	}
	t.Logf("GET /users/@me = %v", raw)
}

func TestLiveGenerateShareLink(t *testing.T) {
	c := liveClient(t)
	link, err := c.GenerateShareLink(t.Context(), "zerino-live")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(link, "https://") {
		t.Fatalf("link = %q, want an https URL", link)
	}
	t.Logf("share link = %s", link)
}

func TestLiveUserInfo(t *testing.T) {
	c := liveClient(t)
	userOpenID := os.Getenv("QQ_USER_OPENID")
	if userOpenID == "" {
		t.Skip("set QQ_USER_OPENID to a friend of the bot to run this test")
	}
	info, err := c.UserInfo(t.Context(), userOpenID)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("UserInfo = %+v", info)
}

// 无权限（403 或白名单与管理员错误码）视为预期并跳过。
func skipIfDenied(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	var apiErr *api.Error
	if errors.As(err, &apiErr) && (apiErr.HTTPStatus == http.StatusForbidden || slices.Contains([]int{40012010, 40011030, 11253, 11281, 11282}, apiErr.Code)) {
		t.Logf("platform error: http %d, code %d, message %q", apiErr.HTTPStatus, apiErr.Code, apiErr.Message)
		t.Skip("the platform denied the call")
	}
	t.Fatal(err)
}

func TestLiveListJoinStrategies(t *testing.T) {
	c := liveClient(t)
	first, err := c.ListJoinStrategies(t.Context(), "", 0)
	skipIfDenied(t, err)
	t.Logf("first page: %d strategies, next cursor %q", len(first.Items), first.NextCursor)
	if first.NextCursor == "" {
		return
	}
	second, err := c.ListJoinStrategies(t.Context(), first.NextCursor, 0)
	skipIfDenied(t, err)
	differs := len(second.Items) != len(first.Items)
	for i := 0; !differs && i < len(second.Items); i++ {
		differs = second.Items[i].ID != first.Items[i].ID
	}
	t.Logf("second page: %d strategies, next cursor %q, differs from the first page: %v", len(second.Items), second.NextCursor, differs)
}

func TestLiveGroupInfo(t *testing.T) {
	c := liveClient(t)
	groupOpenID := os.Getenv("QQ_GROUP_OPENID")
	if groupOpenID == "" {
		t.Skip("set QQ_GROUP_OPENID to a group of the bot to run this test")
	}
	info, err := c.GroupInfo(t.Context(), groupOpenID)
	skipIfDenied(t, err)
	t.Logf("GroupInfo = %+v", info)
}
