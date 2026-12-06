package event

import "encoding/json"

// Payload 是平台推送的信封。
// Op 为 [OpDispatch] 时是事件推送，Type 是事件类型，Data 是事件内容。
type Payload struct {
	ID   string          `json:"id,omitempty"`
	Op   Opcode          `json:"op"`
	Seq  int64           `json:"s,omitempty"`
	Type string          `json:"t,omitempty"`
	Data json.RawMessage `json:"d,omitempty"`
}

// Opcode 是信封的操作码，表示这次推送是事件还是别的消息，例如回调地址验证。
// 取值由平台决定，WebSocket 网关还会发来下面的常量以外的取值，例如心跳。
type Opcode int

// 信封的 op 取值。
const (
	OpDispatch   Opcode = 0  // 事件推送
	OpValidation Opcode = 13 // 回调地址验证
)
