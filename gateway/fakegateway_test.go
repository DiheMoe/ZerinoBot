package gateway

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 限制服务端心跳次数，防止 synctest 下未停连接一直拨快时间直到超时。
const maxHeartbeats = 1000

// 通过 net.Pipe 建连，兼容 testing/synctest 持久阻塞。
type fakeServer struct {
	t     *testing.T
	conns chan *serverConn
	token string // 客户端在 Identify 和 Resume 里应该带着的 access token，默认是 testToken

	noACK atomic.Bool // 为 true 时服务端不响应心跳，心跳和其他消息一样交给测试读取

	mu       sync.Mutex
	beats    []beat             // 响应了的心跳
	received int                // 收到的心跳数，包括没有响应的
	stop     context.CancelFunc // 停止 Run，由 stopRun 设置
}

type beat struct {
	at time.Time
	d  string
}

func newFakeServer(t *testing.T) *fakeServer {
	return &fakeServer{t: t, conns: make(chan *serverConn, 16), token: testToken}
}

func (s *fakeServer) transport() *http.Transport {
	return &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			client, server := net.Pipe()
			go s.serve(server)
			return client, nil
		},
	}
}

func (s *fakeServer) serve(nc net.Conn) {
	br := bufio.NewReader(nc)
	req, err := http.ReadRequest(br)
	if err != nil {
		_ = nc.Close()
		return
	}
	if _, err := io.WriteString(nc, handshakeResponse(req)); err != nil {
		_ = nc.Close()
		return
	}
	sc := newServerConn(s.t, nc, br, s.answer)
	s.t.Cleanup(sc.drop)
	s.conns <- sc
}

func (s *fakeServer) accept() *serverConn {
	return <-s.conns
}

func (s *fakeServer) stopRun(stop context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop = stop
}

func (s *fakeServer) answer(sc *serverConn, msg []byte) bool {
	var m gatewayMsg
	if json.Unmarshal(msg, &m) != nil || m.Op != opHeartbeat {
		return true
	}
	ack := !s.noACK.Load()
	s.mu.Lock()
	s.received++
	if ack {
		s.beats = append(s.beats, beat{time.Now(), string(m.D)})
	}
	n, stop := s.received, s.stop
	s.mu.Unlock()
	if n > maxHeartbeats {
		if n == maxHeartbeats+1 {
			s.t.Errorf("server received more than %d heartbeats, a connection does not stop", maxHeartbeats)
		}
		if stop != nil {
			stop()
		}
		sc.drop()
		return false
	}
	if ack {
		_ = sc.writeRaw(serverFrame(true, frameText, []byte(`{"op":11}`)))
	}
	return !ack
}

func (s *fakeServer) heartbeats() []beat {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.beats)
}

func (s *fakeServer) hello(t *testing.T) *serverConn {
	t.Helper()
	sc := s.accept()
	sc.send(t, golden(t, "hello.json"))
	return sc
}

func (s *fakeServer) identify(t *testing.T) (*serverConn, identifyMsg) {
	t.Helper()
	sc := s.hello(t)
	var d identifyMsg
	if err := json.Unmarshal(sc.expect(t, opIdentify).D, &d); err != nil {
		t.Fatal(err)
	}
	if d.Token != "QQBot "+s.token {
		t.Fatalf("identify token = %q, want QQBot %s", d.Token, s.token)
	}
	return sc, d
}

type identifyMsg struct {
	Token   string  `json:"token"`
	Intents Intents `json:"intents"`
	Shard   [2]int  `json:"shard"`
}

func (s *fakeServer) resume(t *testing.T, saved savedSession) *serverConn {
	t.Helper()
	sc := s.hello(t)
	var d struct {
		Token     string `json:"token"`
		SessionID string `json:"session_id"`
		Seq       int64  `json:"seq"`
	}
	if err := json.Unmarshal(sc.expect(t, opResume).D, &d); err != nil {
		t.Fatal(err)
	}
	if d.Token != "QQBot "+s.token || d.SessionID != saved.SessionID || d.Seq != saved.Seq {
		t.Fatalf("resume d = %+v, want token QQBot %s, session %s and seq %d", d, s.token, saved.SessionID, saved.Seq)
	}
	return sc
}

func (s *fakeServer) ready(t *testing.T) *serverConn {
	t.Helper()
	sc, _ := s.identify(t)
	sc.send(t, golden(t, "ready.json"))
	return sc
}

func (s *fakeServer) resumed(t *testing.T, saved savedSession) *serverConn {
	t.Helper()
	sc := s.resume(t, saved)
	sc.send(t, golden(t, "resumed.json"))
	return sc
}

type clientFrame struct {
	opcode  byte
	payload []byte
}

type serverConn struct {
	t      *testing.T
	nc     net.Conn
	br     *bufio.Reader
	frames chan clientFrame // 客户端关闭连接后被关闭
	onText func(sc *serverConn, msg []byte) bool

	wlock chan struct{}
}

func newServerConn(t *testing.T, nc net.Conn, br *bufio.Reader, onText func(*serverConn, []byte) bool) *serverConn {
	sc := &serverConn{t: t, nc: nc, br: br, frames: make(chan clientFrame, 256), onText: onText, wlock: make(chan struct{}, 1)}
	go sc.readFrames()
	return sc
}

func (sc *serverConn) readFrames() {
	defer close(sc.frames)
	for {
		f, err := readClientFrame(sc.br)
		if err != nil {
			return
		}
		if f.opcode == frameText && sc.onText != nil && !sc.onText(sc, f.payload) {
			continue
		}
		select {
		case sc.frames <- f:
		default:
			sc.t.Errorf("client sent more than %d frames that the test did not read", cap(sc.frames))
			_ = sc.nc.Close()
			return
		}
	}
}

func readClientFrame(r *bufio.Reader) (clientFrame, error) {
	var h [8]byte
	if _, err := io.ReadFull(r, h[:2]); err != nil {
		return clientFrame{}, err
	}
	if h[0]&0xF0 != 0x80 {
		return clientFrame{}, fmt.Errorf("client frame byte 0 = %#x, want FIN set and RSV clear", h[0])
	}
	if h[1]&0x80 == 0 {
		return clientFrame{}, errors.New("client frame is not masked")
	}
	opcode := h[0] & 0x0F
	n := uint64(h[1] & 0x7F)
	switch n {
	case 126:
		if _, err := io.ReadFull(r, h[:2]); err != nil {
			return clientFrame{}, err
		}
		n = uint64(binary.BigEndian.Uint16(h[:2]))
	case 127:
		if _, err := io.ReadFull(r, h[:8]); err != nil {
			return clientFrame{}, err
		}
		n = binary.BigEndian.Uint64(h[:8])
	}
	if n > maxMessageSize {
		return clientFrame{}, fmt.Errorf("client frame length %d is larger than %d", n, maxMessageSize)
	}
	var mask [4]byte
	if _, err := io.ReadFull(r, mask[:]); err != nil {
		return clientFrame{}, err
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(r, p); err != nil {
		return clientFrame{}, err
	}
	for i := range p {
		p[i] ^= mask[i%4]
	}
	return clientFrame{opcode: opcode, payload: p}, nil
}

func (sc *serverConn) writeRaw(b []byte) error {
	sc.wlock <- struct{}{}
	defer func() { <-sc.wlock }()
	_, err := sc.nc.Write(b)
	return err
}

func (sc *serverConn) send(t *testing.T, s string) {
	t.Helper()
	if err := sc.writeRaw(serverFrame(true, frameText, []byte(s))); err != nil {
		t.Fatalf("send: %v", err)
	}
}

func (sc *serverConn) sendClose(t *testing.T, code int, reason string) {
	t.Helper()
	p := binary.BigEndian.AppendUint16(nil, uint16(code))
	p = append(p, reason...)
	if err := sc.writeRaw(serverFrame(true, frameClose, p)); err != nil {
		t.Fatalf("send close: %v", err)
	}
}

func (sc *serverConn) next(t *testing.T) clientFrame {
	t.Helper()
	f, ok := <-sc.frames
	if !ok {
		t.Fatal("client closed the connection")
	}
	return f
}

func (sc *serverConn) expectClosed(t *testing.T) {
	t.Helper()
	if f, ok := <-sc.frames; ok {
		t.Fatalf("client sent a frame with opcode %d and payload %q, want it to close the connection", f.opcode, f.payload)
	}
}

func (sc *serverConn) waitClosed() {
	for range sc.frames {
	}
}

func (sc *serverConn) drop() {
	_ = sc.nc.Close()
}
