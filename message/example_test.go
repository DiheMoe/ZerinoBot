package message_test

import (
	"fmt"

	"github.com/DiheMoe/ZerinoBot/message"
)

// 在群里的 Markdown 消息里 @ 一个群成员。
func ExampleAtUser() {
	memberOpenID := "E3F4A1B2C3D4E5F6A1B2C3D4E5F6A1B2" // 例如事件里的 Author.MemberOpenID
	m := message.Markdown(message.AtUser(memberOpenID) + " 你的快递到了")
	fmt.Println(m.Markdown)
	// Output: <qqbot-at-user id="E3F4A1B2C3D4E5F6A1B2C3D4E5F6A1B2" /> 你的快递到了
}
