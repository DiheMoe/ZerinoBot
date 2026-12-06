package main

import (
	"net/http"
	"time"

	"golang.org/x/time/rate"

	zerino "github.com/DiheMoe/ZerinoBot"
)

type limitedTransport struct {
	limiter *rate.Limiter
	next    http.RoundTripper
}

func (t limitedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := t.limiter.Wait(r.Context()); err != nil {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, err
	}
	return t.next.RoundTrip(r)
}

// cooldown 限制同一会话在 d 内只触发一次，应通过 Plugin.UseRoute 挂在需冷却的插件上。
func cooldown(d time.Duration) zerino.Middleware {
	return func(next zerino.Handler) zerino.Handler {
		return func(c *zerino.Ctx) error {
			ok, err := c.Store().SetNX(c, "cooldown:"+c.SessionKey(), []byte("1"), d)
			if err != nil {
				return err
			}
			if !ok {
				return c.Reply("操作太频繁，请稍后再试")
			}
			return next(c)
		}
	}
}
