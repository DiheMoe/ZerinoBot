package message_test

import (
	"encoding/json"
	"testing"

	"github.com/DiheMoe/ZerinoBot/message"
)

func TestKeyboardJSON(t *testing.T) {
	custom := &message.Keyboard{Rows: []message.Row{{Buttons: []message.Button{{
		ID:         "btn_signin",
		RenderData: message.RenderData{Label: "签到", Style: message.StyleBlueBorder},
		Action: message.Action{
			Type:       message.ActionCommand,
			Permission: message.Permission{Type: message.PermissionEveryone},
			Data:       "/签到",
			Enter:      true,
		},
	}}}}}
	want := `{"content":{"rows":[{"buttons":[{"id":"btn_signin","render_data":{"label":"签到","style":1}` +
		`,"action":{"type":2,"permission":{"type":2},"data":"/签到","enter":true}}]}]}}`
	got, err := json.Marshal(custom)
	if err != nil || string(got) != want {
		t.Fatalf("custom keyboard = %s, %v\nwant %s", got, err, want)
	}

	got, err = json.Marshal(&message.Keyboard{TemplateID: "1070001"})
	if err != nil || string(got) != `{"id":"1070001"}` {
		t.Fatalf("template keyboard = %s, %v", got, err)
	}
}
