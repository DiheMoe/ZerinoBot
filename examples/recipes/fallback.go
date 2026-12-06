package main

import (
	"errors"

	zerino "github.com/DiheMoe/ZerinoBot"
	"github.com/DiheMoe/ZerinoBot/message"
)

// notify 先尝试被动回复，回复窗口关闭时改发主动消息。
func notify(c *zerino.Ctx, text string) error {
	err := c.Reply(text)
	if !errors.Is(err, zerino.ErrPassiveWindowClosed) {
		return err
	}
	_, err = c.SendProactive(message.Text(text))
	return err
}
