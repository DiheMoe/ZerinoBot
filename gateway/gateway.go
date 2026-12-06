package gateway

import (
	"log/slog"
	"net/http"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/store"
)

// Intents 是 Identify 时订阅的事件类别，每一位代表一类事件。
type Intents uint32

const (
	// IntentGroupAndC2C 对应平台的 GROUP_AND_C2C_EVENT（群 @ 消息、单聊消息及好友与群开关通知）。
	IntentGroupAndC2C Intents = 1 << 25

	// IntentInteraction 对应平台的 INTERACTION（交互事件）。
	IntentInteraction Intents = 1 << 26

	// DefaultIntents 是 Run 默认订阅的事件类别。
	DefaultIntents = IntentGroupAndC2C | IntentInteraction
)

const (
	handshakeTimeout    = 10 * time.Second
	helloTimeout        = 10 * time.Second
	heartbeatACKTimeout = 10 * time.Second
	writeTimeout        = 10 * time.Second
	storeTimeout        = 5 * time.Second
	dispatchTimeout     = 5 * time.Second

	minHeartbeat = time.Second
	maxHeartbeat = time.Minute

	minBackoff = time.Second
	maxBackoff = time.Minute

	stableAfter = 10 * time.Second

	maxShards      = 1024
	maxMessageSize = 1 << 20

	sessionArea = "gateway"
)

type config struct {
	intents   Intents
	transport http.RoundTripper
	logger    *slog.Logger
}

type gateway struct {
	bot      *zerino.Bot
	sessions store.Store
	cfg      config
	gate     identifyGate
}
