package api

import (
	"context"
	"errors"
)

// BotInfo 是机器人的基本资料。
type BotInfo struct {
	ID               string `json:"id"`
	Username         string `json:"username"`
	Avatar           string `json:"avatar"`
	UnionOpenID      string `json:"union_openid"`
	UnionUserAccount string `json:"union_user_account"`
	ShareURL         string `json:"share_url"`
	WelcomeMsg       string `json:"welcome_msg"`
}

// BotInfo 返回机器人的基本资料，对应 GET /users/@me。
func (c *Client) BotInfo(ctx context.Context) (BotInfo, error) {
	return callJSON[BotInfo](ctx, c, nil, "GET /users/@me")
}

// UserInfo 是单聊用户的基本信息。
type UserInfo struct {
	UnionOpenID       string `json:"union_openid"`
	Username          string `json:"username"`
	Avatar            string `json:"avatar"`
	AllowProactiveMsg bool   `json:"allow_proactive_msg"`
}

// UserInfo 返回单聊用户基本信息，对应 GET /v2/users/{user_openid}/info。
// 官方文档说非好友返回错误码 40184001，这一点没有实测过。
func (c *Client) UserInfo(ctx context.Context, userOpenID string) (UserInfo, error) {
	return callJSON[UserInfo](ctx, c, nil, "GET /v2/users/{user_openid}/info", userOpenID)
}

// GenerateShareLink 生成加好友分享链接，对应 POST /v2/generate_url_link。
// callbackData 最长 32 字符，用户通过该链接加好友时会出现在 [event.FriendAdd] 的 SceneParam 中。
func (c *Client) GenerateShareLink(ctx context.Context, callbackData string) (string, error) {
	body := struct {
		CallbackData string `json:"callback_data,omitempty"`
	}{callbackData}
	const route = "POST /v2/generate_url_link"
	resp, err := callJSON[shareLinkResponse](ctx, c, body, route)
	if err != nil {
		return "", err
	}
	if resp.Data.URL == "" {
		return "", errors.New("api: " + route + ": response has no url")
	}
	return resp.Data.URL, nil
}

type shareLinkResponse struct {
	Data struct {
		URL string `json:"url"`
	} `json:"data"`
}
