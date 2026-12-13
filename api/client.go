package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultBaseURL 是 OpenAPI 正式环境的地址。
	DefaultBaseURL = "https://api.bot.qq.com"
	// SandboxBaseURL 是 OpenAPI 沙箱环境的地址，群聊测试请用 [DefaultBaseURL] 配合开发体验号码（沙箱发群回复会返回 40012004）。
	SandboxBaseURL = "https://sandbox.api.sgroup.qq.com"
	// DefaultTokenURL 是获取 access token 的地址。
	DefaultTokenURL = "https://api.bot.qq.com/app/getAppAccessToken"
)

const defaultTimeout = 30 * time.Second

// OpenAPI 只支持 HTTP/1.1，而 http.DefaultTransport 每个主机只保留 2 个空闲连接，
// 并发调用时多出的连接用完即关，下次调用又要重新建立 TCP 连接并完成 TLS 握手。
const defaultMaxIdleConnsPerHost = 64

// defaultTransport 是未传入 http.Client 的 Client 共用的 Transport，连接池按主机在各个 Client 之间共享。
// 它在首次使用时克隆 http.DefaultTransport 并调大每个主机的空闲连接数，http.DefaultTransport 被替换为其他实现时直接沿用。
var defaultTransport = sync.OnceValue(func() http.RoundTripper {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	t = t.Clone()
	t.MaxIdleConnsPerHost = defaultMaxIdleConnsPerHost
	return t
})

const maxResponseSize = 1 << 20

// Client 调用 QQ 开放平台的 OpenAPI，必须用 [NewClient] 创建，零值不能使用，可被多个 goroutine 同时使用。
// 任意 fmt 或日志格式化输出中均隐藏 secret、签名私钥和 access token。
type Client struct {
	appID    string
	baseURL  string
	tokenURL string
	http     *http.Client
	// 放进闭包函数背后，防止 fmt 的任意格式动词打印出 secret 或 token。
	secrets func() *secrets
}

type secrets struct {
	secret    string
	signKey   ed25519.PrivateKey
	verifyKey ed25519.PublicKey
	token     tokenCache
}

// Option 修改 [NewClient] 创建的 Client 的配置。
type Option func(*Client)

// WithHTTPClient 设置发请求用的 http.Client，默认超时 30 秒且禁止重定向以防 307/308 转发泄露 secret，
// 默认 Transport 克隆自 http.DefaultTransport，每个主机保留 64 个空闲连接，在未传入 http.Client 的 Client 之间共用。
// c 的 CheckRedirect 为 nil 时会在副本上禁用重定向，传 nil 时使用默认值。
// 自行传入时建议调大 Transport 的 MaxIdleConnsPerHost，OpenAPI 只支持 HTTP/1.1，并发调用会用到多个连接。
func WithHTTPClient(c *http.Client) Option {
	return func(cl *Client) { cl.http = c }
}

// WithBaseURL 设置 OpenAPI 的地址，默认是 [DefaultBaseURL]。
func WithBaseURL(u string) Option {
	return func(cl *Client) { cl.baseURL = u }
}

// WithTokenURL 设置获取 access token 的地址，默认是 [DefaultTokenURL]。
func WithTokenURL(u string) Option {
	return func(cl *Client) { cl.tokenURL = u }
}

// NewClient 创建一个 Client。
func NewClient(appID, secret string, opts ...Option) *Client {
	s := &secrets{secret: secret}
	s.signKey, s.verifyKey = callbackKeys(secret)
	c := &Client{appID: appID, secrets: func() *secrets { return s }}
	for _, o := range opts {
		o(c)
	}
	if c.baseURL == "" {
		c.baseURL = DefaultBaseURL
	}
	if c.tokenURL == "" {
		c.tokenURL = DefaultTokenURL
	}
	switch {
	case c.http == nil:
		c.http = &http.Client{Transport: defaultTransport(), Timeout: defaultTimeout, CheckRedirect: noRedirect}
	case c.http.CheckRedirect == nil:
		hc := *c.http
		hc.CheckRedirect = noRedirect
		c.http = &hc
	}
	return c
}

// String 返回仅含 AppID 的描述，例如 api.Client(102012345)。
func (c *Client) String() string { return "api.Client(" + c.appID + ")" }

// GoString 返回与 [Client.String] 相同的描述。
func (c *Client) GoString() string { return c.String() }

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// Do 调用未封装的 OpenAPI 接口，path 须以 / 开头并自行转义路径参数，JSON 编解码 body 与 out。
// 遇 401 时刷新 access token 重试一次。
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	route := method + " " + path
	if !strings.HasPrefix(path, "/") {
		return invalid(route, "path must start with /")
	}
	data, err := c.do(ctx, route, method, path, body)
	if err != nil {
		return err
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("api: %s: decode response: %w", route, err)
	}
	return nil
}

func (c *Client) do(ctx context.Context, route, method, path string, body any) ([]byte, error) {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return nil, invalidBecause(route, fmt.Errorf("encode request: %w", err))
		}
	}
	tok, err := c.Token(ctx)
	if err != nil {
		return nil, err
	}
	data, _, err := c.exchange(ctx, method, c.baseURL+path, tok, payload)
	if errors.Is(err, ErrUnauthorized) {
		c.invalidateToken(tok)
		if tok, err = c.Token(ctx); err != nil {
			return nil, err
		}
		data, _, err = c.exchange(ctx, method, c.baseURL+path, tok, payload)
	}
	if err != nil {
		return nil, prefixed(route, err)
	}
	return data, nil
}

func (c *Client) exchange(ctx context.Context, method, url, token string, payload []byte) ([]byte, int, error) {
	var reqBody io.Reader
	if payload != nil {
		reqBody = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reqBody)
	if err != nil {
		return nil, 0, err
	}
	if token != "" {
		req.Header.Set("Authorization", "QQBot "+token)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return nil, 0, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, 0, parseError(resp, data)
	}
	return data, resp.StatusCode, nil
}

func prefixed(route string, err error) error {
	if e, ok := err.(*Error); ok {
		return e
	}
	return fmt.Errorf("api: %s: %w", route, err)
}
