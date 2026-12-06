package event_test

import (
	"encoding/json"
	"fmt"

	"github.com/DiheMoe/ZerinoBot/event"
)

func ExampleDecode() {
	p := &event.Payload{
		Op:   event.OpDispatch,
		ID:   "C2C_MESSAGE_CREATE:1",
		Type: event.TypeC2CMessage,
		Data: json.RawMessage(`{"id":"m1","content":"你好","author":{"user_openid":"u1"}}`),
	}
	e, err := event.Decode(p)
	if err != nil {
		panic(err)
	}
	if m, ok := e.(*event.C2CMessage); ok {
		fmt.Println(m.Author.UserOpenID, m.Content)
	}
	// Output: u1 你好
}

// 从引用消息的 MessageScene 读出被引用消息的索引和文字。
func ExampleMessageScene() {
	p := &event.Payload{
		Op:   event.OpDispatch,
		ID:   "C2C_MESSAGE_CREATE:2",
		Type: event.TypeC2CMessage,
		Data: json.RawMessage(`{"id":"m2","content":"同意","message_type":103,"author":{"user_openid":"u1"},` +
			`"message_scene":{"source":"default","ext":["ref_msg_idx=REFIDX_a1==","msg_idx=REFIDX_b2=="]},` +
			`"msg_elements":[{"msg_idx":"REFIDX_a1==","message_type":103,"content":"明天开会"}]}`),
	}
	e, err := event.Decode(p)
	if err != nil {
		panic(err)
	}
	m := e.(*event.C2CMessage)
	if m.MessageType == event.MessageQuote {
		fmt.Println(m.MessageScene.RefMsgIdx(), m.Elements[0].Content)
	}
	// Output: REFIDX_a1== 明天开会
}

// 把消息里的 QQ 表情换成方括号里的名字。
func ExampleReplaceFaces() {
	content := `今天好累<faceType=1,faceId="111",ext="eyJ0ZXh0Ijoi5Y+v5oCcIn0=">`
	fmt.Println(event.ReplaceFaces(content, func(f event.Face) string {
		return "[" + f.Text + "]"
	}))
	// Output: 今天好累[可怜]
}
