package webhook_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/webhook"
	"github.com/DiheMoe/ZerinoBot/zerinotest"
)

func TestReplayedRequestIsHandledOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var handled atomic.Int32
		bot := zerinotest.New(t, func(b *zerino.Bot) {
			b.OnCommand("ping").Handle(func(*zerino.Ctx) error {
				handled.Add(1)
				return nil
			})
		}).Bot()
		h := webhook.NewHandler(bot, webhook.WithLogger(slog.New(slog.DiscardHandler)))
		body := []byte(`{"op":0,"id":"C2C_MESSAGE_CREATE:1","t":"C2C_MESSAGE_CREATE","d":{"id":"m1","content":"ping","author":{"user_openid":"u1"}}}`)
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		sig := bot.API().Sign(ts, body)
		begin := time.Now()
		var codes []int
		for _, at := range []time.Duration{0, 5 * time.Minute, 10 * time.Minute, 12 * time.Minute, 20 * time.Minute} {
			time.Sleep(at - time.Since(begin))
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/callback", bytes.NewReader(body))
			req.Header.Set("X-Bot-Appid", bot.AppID())
			req.Header.Set("X-Signature-Timestamp", ts)
			req.Header.Set("X-Signature-Ed25519", sig)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			codes = append(codes, rec.Code)
			synctest.Wait()
		}
		if want := []int{http.StatusOK, http.StatusOK, http.StatusOK, http.StatusUnauthorized, http.StatusUnauthorized}; !slices.Equal(codes, want) {
			t.Errorf("status codes = %v, want %v", codes, want)
		}
		if n := handled.Load(); n != 1 {
			t.Fatalf("handler ran %d times, want 1", n)
		}
	})
}
