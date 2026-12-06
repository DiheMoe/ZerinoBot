package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/api"
	"github.com/DiheMoe/ZerinoBot/store"
)

// ErrSessionStartLimitReached 表示平台网关会话配额已用完，错误信息包含重置时间。
var ErrSessionStartLimitReached = errors.New("gateway: session start limit reached")

// ErrIdentifyRejected 表示首次 Identify 被平台以 op 9 拒绝（常见原因是订阅了无权限的事件类别）。
var ErrIdentifyRejected = errors.New("gateway: identify rejected")

// Option 修改 [Run] 的配置。
type Option func(*config)

// WithIntents 设置 Identify 订阅的事件类别（默认 [DefaultIntents]），变更后下次启动会重新 Identify，i 为 0 时 panic。
// [DefaultIntents] 收不到群成员进退群事件。
func WithIntents(i Intents) Option {
	if i == 0 {
		panic("gateway: intents must not be zero")
	}
	return func(c *config) { c.intents = i }
}

// WithTransport 设置 WebSocket 握手用的 http.RoundTripper，默认是 http.DefaultTransport，传 nil 时使用默认值。
// 传给 [zerino.WithHTTPClient] 的 client 不用于握手，经代理或自定义 TLS 配置访问平台时须在这里传入它的 Transport。
// 握手限时 10 秒，超时后 http.Transport 仍在后台继续建立连接，所以自定义的 http.Transport 应设置 TLSHandshakeTimeout。
func WithTransport(rt http.RoundTripper) Option {
	return func(c *config) { c.transport = rt }
}

// WithLogger 设置日志用的 slog.Logger，默认使用 bot.Logger()。
func WithLogger(l *slog.Logger) Option {
	return func(c *config) { c.logger = l }
}

func newConfig(opts []Option) config {
	c := config{intents: DefaultIntents}
	for _, o := range opts {
		o(&c)
	}
	if c.transport == nil {
		c.transport = http.DefaultTransport
	}
	return c
}

// Run 连接 QQ 开放平台 WebSocket 网关并向 bot 派发事件，直到 ctx 取消或遇到不可恢复的错误，bot 为 nil 时 panic。
// 内部通过 [zerino.Bot.Run] 管理生命周期（bot 已在运行时仅连接网关），断线后按指数退避（最长 60 秒）无限重连。
// 连接多个网关分片按官方文档实现，没有实测过。
//
// 不可恢复错误包括：首次 GET /gateway/bot 失败、网关分片数超过 1024、Transport 不支持 Upgrade、bot 已停（[zerino.ErrNotRunning]）、配额耗尽（[ErrSessionStartLimitReached]）、首次 Identify 被拒（[ErrIdentifyRejected]）以及致命关闭码（可用 errors.As 取出 [*CloseError]）。
func Run(ctx context.Context, bot *zerino.Bot, opts ...Option) error {
	if bot == nil {
		panic("gateway: nil bot")
	}
	g := &gateway{bot: bot, sessions: bot.StoreFor(sessionArea), cfg: newConfig(opts)}
	if g.cfg.logger == nil {
		g.cfg.logger = bot.Logger()
	}
	return bot.Run(ctx, g.run)
}

func (g *gateway) run(ctx context.Context) error {
	info, err := g.fetch(ctx)
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Shards > maxShards {
		return fmt.Errorf("gateway: GET /gateway/bot returned %d shards, zerino supports at most %d", info.Shards, maxShards)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make([]error, info.Shards)
	var wg sync.WaitGroup
	for i := range info.Shards {
		s := g.newShard(i, info.Shards)
		wg.Go(func() {
			if err := s.run(ctx, info); err != nil {
				errs[i] = err
				cancel()
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

const identifyWindow = 5 * time.Second

func (g *gateway) fetch(ctx context.Context) (api.GatewayBot, error) {
	info, err := g.bot.API().GatewayBot(ctx)
	if err != nil {
		return api.GatewayBot{}, fmt.Errorf("gateway: get gateway address: %w", err)
	}
	if _, err := httpURL(info.URL); err != nil {
		return api.GatewayBot{}, err
	}
	info.Shards = max(info.Shards, 1)
	info.SessionStartLimit.MaxConcurrency = max(info.SessionStartLimit.MaxConcurrency, 1)
	return info, nil
}

type identifyGate struct {
	mu   sync.Mutex
	next time.Time
}

func (g *identifyGate) wait(ctx context.Context, interval time.Duration) error {
	g.mu.Lock()
	now := time.Now()
	at := g.next
	if at.Before(now) {
		at = now
	}
	g.next = at.Add(interval)
	g.mu.Unlock()
	return sleep(ctx, at.Sub(now))
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func backoff(n int) time.Duration {
	d := minBackoff
	for i := 1; i < n && d < maxBackoff; i++ {
		d *= 2
	}
	d = min(d, maxBackoff)
	return d/2 + rand.N(d/2+1)
}

func (s *shard) run(ctx context.Context, info api.GatewayBot) error {
	resumeBy := time.Now().Add(sessionTTL)
	s.load(ctx)
	failures := 0
	for ctx.Err() == nil {
		if failures > 0 {
			if sleep(ctx, backoff(failures)) != nil {
				break
			}
			var err error
			info, err = s.g.fetch(ctx)
			if ctx.Err() != nil {
				break
			}
			if err != nil {
				s.log.WarnContext(ctx, "get gateway address failed", "err", err)
				failures++
				continue
			}
		}
		if !s.established.Load() && !time.Now().Before(resumeBy) {
			s.sess.reset()
		}
		if id, _ := s.sess.get(); id == "" {
			l := info.SessionStartLimit
			if l.Remaining != nil && *l.Remaining <= 0 {
				return fmt.Errorf("%w: resets in %s", ErrSessionStartLimitReached, l.ResetAfter)
			}
			if s.g.gate.wait(ctx, identifyWindow/time.Duration(l.MaxConcurrency)) != nil {
				break
			}
		}
		stable, err := s.connect(ctx, info.URL)
		if ctx.Err() != nil {
			break
		}
		if errors.Is(err, zerino.ErrNotRunning) {
			return err
		}
		switch nextAction(err) {
		case actionStop:
			if errors.Is(err, ErrIdentifyRejected) {
				return fmt.Errorf("%w (intents %d)", err, s.g.cfg.intents)
			}
			return err
		case actionIdentify:
			s.sess.reset()
		}
		s.log.WarnContext(ctx, "gateway connection ended", "err", err)
		if stable {
			failures = 1
		} else {
			failures++
		}
	}
	s.log.InfoContext(ctx, "gateway stopped")
	return nil
}

func (s *shard) load(ctx context.Context) {
	lctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	data, err := s.g.sessions.Get(lctx, s.savedSessionKey())
	if errors.Is(err, store.ErrNotFound) {
		return
	}
	if err != nil {
		s.log.WarnContext(ctx, "load gateway session", "err", err)
		return
	}
	saved, ok := decodeSession(data)
	if !ok {
		s.log.WarnContext(ctx, "invalid gateway session ignored")
		return
	}
	if saved.Intents != s.g.cfg.intents {
		s.log.InfoContext(ctx, "gateway session with other intents ignored")
		return
	}
	s.sess.start(saved.SessionID, saved.Seq)
}
