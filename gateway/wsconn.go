package gateway

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const websocketGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

const closeNoStatus = 1005

var (
	errNotUpgradable = errors.New("gateway: transport does not support connection upgrade")
	errWriteTimeout  = errors.New("gateway: write timed out")
)

// CloseError 表示平台发送了致命的 WebSocket 关闭帧（如 4914 表示机器人下架）。
type CloseError struct {
	Code   int    // 无关闭码时为 1005
	Reason string // 原始关闭原因，未必是合法 UTF-8
}

// Error 返回包含关闭码和转义后原因的描述。
func (e *CloseError) Error() string {
	return fmt.Sprintf("gateway: platform closed the connection with code %d: %q", e.Code, e.Reason)
}

type conn struct {
	rwc io.ReadWriteCloser
	fr  *frameReader

	// 用 channel 代替 sync.Mutex，使 testing/synctest 可识别持久阻塞。
	wlock chan struct{}
	wbuf  []byte

	mu     sync.Mutex
	closed bool
	cause  error
}

func dial(ctx context.Context, rt http.RoundTripper, rawURL string) (*conn, error) {
	u, err := httpURL(rawURL)
	if err != nil {
		return nil, err
	}
	key := newKey()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("gateway: handshake: %w", err)
	}
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Sec-WebSocket-Key", key)
	req.Header.Set("Sec-WebSocket-Version", "13")
	resp, err := rt.RoundTrip(req)
	if err != nil {
		return nil, fmt.Errorf("gateway: handshake: %w", err)
	}
	rwc, err := upgraded(resp, key)
	if err != nil {
		_ = resp.Body.Close()
		return nil, err
	}
	return newConn(rwc), nil
}

func newConn(rwc io.ReadWriteCloser) *conn {
	return &conn{rwc: rwc, fr: &frameReader{r: bufio.NewReader(rwc)}, wlock: make(chan struct{}, 1)}
}

func httpURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("gateway: invalid gateway url: %w", err)
	}
	switch u.Scheme {
	case "wss":
		u.Scheme = "https"
	case "ws":
		u.Scheme = "http"
	default:
		return "", fmt.Errorf("gateway: invalid gateway url %q: scheme must be wss or ws", raw)
	}
	if u.Host == "" {
		return "", fmt.Errorf("gateway: invalid gateway url %q: no host", raw)
	}
	return u.String(), nil
}

func upgraded(resp *http.Response, key string) (io.ReadWriteCloser, error) {
	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		if len(body) == 0 {
			return nil, fmt.Errorf("gateway: handshake: unexpected status %d", resp.StatusCode)
		}
		return nil, fmt.Errorf("gateway: handshake: unexpected status %d: %q", resp.StatusCode, body)
	}
	switch {
	case !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket"):
		return nil, errors.New("gateway: handshake: response does not upgrade to websocket")
	case !hasToken(resp.Header, "Connection", "upgrade"):
		return nil, errors.New("gateway: handshake: response has no Connection: Upgrade")
	case resp.Header.Get("Sec-WebSocket-Accept") != acceptKey(key):
		return nil, errors.New("gateway: handshake: wrong Sec-WebSocket-Accept")
	case resp.Header.Get("Sec-WebSocket-Extensions") != "":
		return nil, errors.New("gateway: handshake: server selected an extension")
	case resp.Header.Get("Sec-WebSocket-Protocol") != "":
		return nil, errors.New("gateway: handshake: server selected a subprotocol")
	}
	rwc, ok := resp.Body.(io.ReadWriteCloser)
	if !ok {
		return nil, fmt.Errorf("%w: the 101 response body %T is not writable", errNotUpgradable, resp.Body)
	}
	return rwc, nil
}

func hasToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for item := range strings.SplitSeq(v, ",") {
			if strings.EqualFold(strings.TrimSpace(item), token) {
				return true
			}
		}
	}
	return false
}

func newKey() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return base64.StdEncoding.EncodeToString(b[:])
}

func acceptKey(key string) string {
	sum := sha1.Sum([]byte(key + websocketGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func (c *conn) readMessage() ([]byte, error) {
	for {
		op, p, err := c.fr.next()
		if errors.Is(err, errMessageTooLarge) {
			return nil, err
		}
		if err != nil {
			return nil, c.failure(fmt.Errorf("gateway: read: %w", err))
		}
		switch op {
		case frameText, frameBinary:
			return p, nil
		case framePing:
			if err := c.write(framePong, p); err != nil {
				return nil, err
			}
		case frameClose:
			if len(p) == 1 {
				return nil, fmt.Errorf("%w: close frame has a 1 byte payload", errProtocol)
			}
			// 放宽对 Reason 的 UTF-8 校验，确保能取出关闭码以决定重连策略。
			ce := &CloseError{Code: closeNoStatus}
			if len(p) >= 2 {
				ce.Code, ce.Reason = int(binary.BigEndian.Uint16(p)), string(p[2:])
			}
			_ = c.write(frameClose, nil)
			c.closeWith(ce)
			return nil, ce
		}
	}
}

func (c *conn) write(opcode byte, payload []byte) error {
	c.wlock <- struct{}{}
	defer func() { <-c.wlock }()
	var mask [4]byte
	_, _ = rand.Read(mask[:])
	c.wbuf = appendFrame(c.wbuf[:0], opcode, payload, mask)
	t := time.AfterFunc(writeTimeout, func() { c.closeWith(errWriteTimeout) })
	defer t.Stop()
	if _, err := c.rwc.Write(c.wbuf); err != nil {
		return c.failure(fmt.Errorf("gateway: write: %w", err))
	}
	return nil
}

func (c *conn) closeWith(cause error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed, c.cause = true, cause
	c.mu.Unlock()
	_ = c.rwc.Close()
}

func (c *conn) failure(err error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cause != nil {
		return c.cause
	}
	return err
}
