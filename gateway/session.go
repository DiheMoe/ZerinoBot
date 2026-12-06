package gateway

import (
	"encoding/json"
	"strconv"
	"sync"
	"time"
)

// Store 保存时长与读出后的 Resume 窗口各为 5 分钟，合计短于根包的 15 分钟去重窗口，确保补发事件可被去重。
// 首次收到 READY 或 RESUMED 前不保存，避免延长旧序号的过期时间。
const sessionTTL = 5 * time.Minute

// key 包含网关分片总数以隔离扩缩容，若 savedSession 结构变化须同步更换 key 格式。
func (s *shard) savedSessionKey() string {
	return strconv.Itoa(s.id) + ":" + strconv.Itoa(s.total)
}

type savedSession struct {
	SessionID string  `json:"session_id"`
	Seq       int64   `json:"seq"`
	Intents   Intents `json:"intents"`
}

func decodeSession(data []byte) (savedSession, bool) {
	var s savedSession
	if json.Unmarshal(data, &s) != nil || s.SessionID == "" || s.Seq < 0 {
		return savedSession{}, false
	}
	return s, true
}

type gatewaySession struct {
	mu  sync.Mutex
	id  string
	seq int64
}

func (s *gatewaySession) get() (id string, seq int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id, s.seq
}

func (s *gatewaySession) start(id string, seq int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.id, s.seq = id, seq
}

func (s *gatewaySession) advance(seq int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq = max(s.seq, seq)
}

func (s *gatewaySession) reset() {
	s.start("", 0)
}
