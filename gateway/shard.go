package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"sync/atomic"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/event"
)

const (
	opDispatch       = 0
	opHeartbeat      = 1 // 心跳，客户端和平台都可能发
	opIdentify       = 2
	opResume         = 6
	opReconnect      = 7
	opInvalidSession = 9
	opHello          = 10
	opHeartbeatACK   = 11
)

var (
	errHelloTimeout     = errors.New("gateway: no hello from the platform")
	errHeartbeatTimeout = errors.New("gateway: heartbeat not acknowledged")
	errReconnect        = errors.New("gateway: platform asked to reconnect")
	errInvalidSession   = errors.New("gateway: platform reported an invalid session")
)

type action int

const (
	actionResume action = iota
	actionIdentify
	actionStop
)

// 关闭码分类按官方文档的错误码表，其余 4000-4999 均重新 Identify。
func nextAction(err error) action {
	if errors.Is(err, errInvalidSession) {
		return actionIdentify
	}
	if errors.Is(err, errNotUpgradable) || errors.Is(err, ErrIdentifyRejected) {
		return actionStop
	}
	var ce *CloseError
	if !errors.As(err, &ce) {
		return actionResume
	}
	switch c := ce.Code; {
	case c == 4001, c == 4002, c >= 4010 && c <= 4014, c == 4914, c == 4915:
		return actionStop
	case c == 4008, c == 4009:
		return actionResume
	case c >= 4000 && c <= 4999:
		return actionIdentify
	}
	return actionResume
}

type shard struct {
	g           *gateway
	id          int
	total       int
	log         *slog.Logger
	sess        gatewaySession
	established atomic.Bool
}

func (g *gateway) newShard(id, total int) *shard {
	return &shard{g: g, id: id, total: total, log: g.cfg.logger.With("appid", g.bot.AppID(), "shard", id)}
}

type outgoing struct {
	Op int `json:"op"`
	D  any `json:"d"`
}

type identifyData struct {
	Token      string            `json:"token"`
	Intents    Intents           `json:"intents"`
	Shard      [2]int            `json:"shard"`
	Properties map[string]string `json:"properties"`
}

type resumeData struct {
	Token     string `json:"token"`
	SessionID string `json:"session_id"`
	Seq       int64  `json:"seq"`
}

func (s *shard) connect(ctx context.Context, url string) (stable bool, err error) {
	tok, err := s.g.bot.API().Token(ctx)
	if err != nil {
		return false, fmt.Errorf("gateway: get access token: %w", err)
	}
	hctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	c, err := dial(hctx, s.g.cfg.transport, url)
	cancel()
	if err != nil {
		return false, err
	}
	s.log.InfoContext(ctx, "gateway connected")
	stop := context.AfterFunc(ctx, func() { c.closeWith(ctx.Err()) })
	defer func() {
		stop()
		c.closeWith(err)
		if nextAction(err) == actionResume {
			s.save(ctx)
		}
	}()
	interval, err := s.hello(c)
	if err != nil {
		return false, err
	}
	if err := s.login(c, tok); err != nil {
		return false, err
	}
	return s.serve(ctx, c, interval)
}

func (s *shard) hello(c *conn) (time.Duration, error) {
	t := time.AfterFunc(helloTimeout, func() { c.closeWith(errHelloTimeout) })
	defer t.Stop()
	msg, err := c.readMessage()
	if err != nil {
		return 0, err
	}
	return parseHello(msg)
}

func parseHello(msg []byte) (time.Duration, error) {
	var p struct {
		Op int `json:"op"`
		D  struct {
			HeartbeatInterval int64 `json:"heartbeat_interval"`
		} `json:"d"`
	}
	if json.Unmarshal(msg, &p) != nil || p.Op != opHello {
		return 0, errors.New("gateway: first message is not hello")
	}
	ms := p.D.HeartbeatInterval
	if ms <= 0 {
		return 0, fmt.Errorf("gateway: invalid heartbeat interval %d", ms)
	}
	// 在毫秒级先钳位，避免转 time.Duration 时溢出。
	ms = min(max(ms, minHeartbeat.Milliseconds()), maxHeartbeat.Milliseconds())
	return time.Duration(ms) * time.Millisecond, nil
}

func (s *shard) login(c *conn, tok string) error {
	id, seq := s.sess.get()
	if id != "" {
		return s.send(c, outgoing{Op: opResume, D: resumeData{Token: "QQBot " + tok, SessionID: id, Seq: seq}})
	}
	return s.send(c, outgoing{Op: opIdentify, D: identifyData{
		Token:      "QQBot " + tok,
		Intents:    s.g.cfg.intents,
		Shard:      [2]int{s.id, s.total},
		Properties: map[string]string{"$os": runtime.GOOS, "$browser": "zerino", "$device": "zerino"},
	}})
}

func (s *shard) serve(ctx context.Context, c *conn, interval time.Duration) (stable bool, err error) {
	acks := make(chan struct{}, 1)
	var progress readProgress
	hbCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.heartbeat(hbCtx, c, interval, acks, &progress)
	}()
	defer func() {
		// 先关连接解除心跳 goroutine 可能阻塞的写操作。
		c.closeWith(err)
		cancel()
		<-done
	}()
	var readyAt time.Time
	for {
		msg, err := c.readMessage()
		if errors.Is(err, errMessageTooLarge) {
			s.log.ErrorContext(ctx, "gateway message dropped", "err", err)
			continue
		}
		if err != nil {
			return stableSince(readyAt), err
		}
		progress.reads.Add(1)
		progress.handling.Store(true)
		err = s.handle(ctx, c, msg, acks, &readyAt)
		progress.handling.Store(false)
		if err != nil {
			return stableSince(readyAt), err
		}
	}
}

type readProgress struct {
	reads    atomic.Uint64
	handling atomic.Bool
}

func stableSince(readyAt time.Time) bool {
	return !readyAt.IsZero() && time.Since(readyAt) >= stableAfter
}

// 发出心跳后在 heartbeatACKTimeout 内未收到 op 11 则断连，若读循环期间仍在推进或处理消息则延后判定。
func (s *shard) heartbeat(ctx context.Context, c *conn, interval time.Duration, acks <-chan struct{}, progress *readProgress) {
	t := time.NewTicker(interval)
	defer t.Stop()
	ackTimer := time.NewTimer(heartbeatACKTimeout)
	ackTimer.Stop()
	defer ackTimer.Stop()
	waiting := false
	var readsAtStart uint64
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.sendHeartbeat(c); err != nil {
				c.closeWith(err)
				return
			}
			if !waiting {
				waiting = true
				readsAtStart = progress.reads.Load()
				ackTimer.Reset(heartbeatACKTimeout)
			}
		case <-acks:
			if waiting {
				waiting = false
				ackTimer.Stop()
				s.save(ctx)
			}
		case <-ackTimer.C:
			if reads := progress.reads.Load(); reads != readsAtStart || progress.handling.Load() {
				readsAtStart = reads
				ackTimer.Reset(heartbeatACKTimeout)
				continue
			}
			c.closeWith(errHeartbeatTimeout)
			return
		}
	}
}

func (s *shard) sendHeartbeat(c *conn) error {
	var d *int64
	if _, seq := s.sess.get(); seq > 0 {
		d = &seq
	}
	return s.send(c, outgoing{Op: opHeartbeat, D: d})
}

func (s *shard) send(c *conn, msg outgoing) error {
	data, _ := json.Marshal(msg)
	return c.write(frameText, data)
}

func (s *shard) handle(ctx context.Context, c *conn, msg []byte, acks chan<- struct{}, readyAt *time.Time) error {
	var p event.Payload
	if err := json.Unmarshal(msg, &p); err != nil {
		s.log.ErrorContext(ctx, "undecodable event dropped", "err", fmt.Errorf("decode gateway message: %w", err))
		return nil
	}
	switch p.Op {
	case opDispatch:
		return s.dispatch(ctx, &p, readyAt)
	case opHeartbeat:
		return s.sendHeartbeat(c)
	case opHeartbeatACK:
		select {
		case acks <- struct{}{}:
		default:
		}
	case opReconnect:
		return errReconnect
	case opInvalidSession:
		if id, _ := s.sess.get(); id == "" && !s.established.Load() {
			return ErrIdentifyRejected
		}
		return errInvalidSession
	default:
		s.log.DebugContext(ctx, "gateway message ignored")
	}
	return nil
}

func (s *shard) dispatch(ctx context.Context, p *event.Payload, readyAt *time.Time) error {
	switch p.Type {
	case "READY":
		var d struct {
			SessionID string `json:"session_id"`
		}
		if json.Unmarshal(p.Data, &d) != nil || d.SessionID == "" {
			return errors.New("gateway: READY has no session_id")
		}
		s.sess.start(d.SessionID, p.Seq)
		s.established.Store(true)
		s.log.InfoContext(ctx, "gateway ready")
		s.save(ctx)
		*readyAt = time.Now()
	case "RESUMED":
		s.sess.advance(p.Seq)
		s.established.Store(true)
		s.log.InfoContext(ctx, "gateway resumed")
		s.save(ctx)
		*readyAt = time.Now()
	default:
		dctx, cancel := context.WithTimeout(ctx, dispatchTimeout)
		err := s.g.bot.Dispatch(dctx, p)
		cancel()
		if errors.Is(err, zerino.ErrNotRunning) {
			return fmt.Errorf("gateway: dispatch event: %w", err)
		}
		if err != nil && ctx.Err() != nil {
			// 关停打断了分发（如去重写入 Store 时被取消），不推进序号，恢复会话后平台会重推该事件。
			return fmt.Errorf("gateway: dispatch event: %w", ctx.Err())
		}
		if err != nil {
			s.log.ErrorContext(ctx, "event dropped", "event_id", p.ID, "event_type", p.Type, "err", err)
		}
		s.sess.advance(p.Seq)
	}
	return nil
}

func (s *shard) save(ctx context.Context) {
	id, seq := s.sess.get()
	if id == "" || !s.established.Load() {
		return
	}
	data, _ := json.Marshal(savedSession{SessionID: id, Seq: seq, Intents: s.g.cfg.intents})
	ctx, cancel := zerino.Detached(ctx)
	defer cancel()
	if err := s.g.sessions.Set(ctx, s.savedSessionKey(), data, sessionTTL); err != nil {
		s.log.WarnContext(ctx, "save gateway session", "err", err)
	}
}
