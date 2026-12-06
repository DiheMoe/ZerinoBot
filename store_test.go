package zerino

import (
	"testing"
	"time"

	"github.com/DiheMoe/ZerinoBot/store"
)

func TestStoreKeys(t *testing.T) {
	// 钉死原始 Store key 格式，避免滚动发布时新旧版本互不兼容。
	raw := store.NewMemory()
	b, _ := newTestBot(WithStore(raw), WithTriggeredMessages())
	b.OnCommand("ping").Handle(func(c *Ctx) error {
		if err := c.Store().Set(c, "score", []byte("1"), 0); err != nil {
			return err
		}
		return c.Reply("pong")
	})
	start(t, b)
	dispatch(t, b, groupMsg("1", "m1", "ping"))
	if _, err := b.ClaimOnce(t.Context(), "report", time.Unix(7200, 0), time.Hour); err != nil {
		t.Fatal(err)
	}
	stop(t, b)
	for _, key := range []string{
		"zerino:app:dedup:msg-1",
		"zerino:app:triggered:msg-1",
		"zerino:app:once:report:7200",
		"zerino:app:app:score",
	} {
		if _, err := raw.Get(t.Context(), key); err != nil {
			t.Errorf("Get(%q) = %v, want the key written by the bot", key, err)
		}
	}
	if v, err := b.Store().Get(t.Context(), "score"); err != nil || string(v) != "1" {
		t.Errorf("Bot.Store().Get(score) = %q, %v, want 1", v, err)
	}
}
