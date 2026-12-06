package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/DiheMoe/ZerinoBot/message"
)

func okClient(body string) (*Client, *fakeTransport) {
	return newTestClient(tokenOK(func(*http.Request, string) *http.Response {
		return respond(http.StatusOK, body)
	}))
}

func TestSendGroupMessage(t *testing.T) {
	c, f := okClient(`{"id":"sent-1","timestamp":"2026-12-01T12:08:54+08:00","ext_info":{"ref_idx":"REFIDX_abc=="}}`)
	m := message.Markdown("## hi").WithKeyboard(&message.Keyboard{TemplateID: "1070001"})
	sent, err := c.SendGroupMessage(t.Context(), "g1", MessageRequest{Message: m, MsgID: "m1", MsgSeq: 2})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 12, 8, 54, 0, time.FixedZone("CST", 8*60*60))
	if sent.ID != "sent-1" || !sent.Timestamp.Equal(at) || sent.MsgIdx != "REFIDX_abc==" {
		t.Fatalf("SentMessage = %+v", sent)
	}
	req := f.apiRequests()[0]
	want := `{"msg_type":2,"markdown":{"content":"## hi"},"keyboard":{"id":"1070001"},"msg_id":"m1","msg_seq":2}`
	if req.method != http.MethodPost || req.url != testBaseURL+"/v2/groups/g1/messages" || req.body != want {
		t.Fatalf("request = %+v\nwant body %s", req, want)
	}
}

func TestSendC2CMessage(t *testing.T) {
	c, f := okClient(`{"id":"sent-2"}`)
	m := message.Text("hi").WithReference("r1")
	if _, err := c.SendC2CMessage(t.Context(), "u1", MessageRequest{Message: m, EventID: "e1", MsgSeq: 1}); err != nil {
		t.Fatal(err)
	}
	req := f.apiRequests()[0]
	want := `{"msg_type":0,"content":"hi","message_reference":{"message_id":"r1"},"event_id":"e1","msg_seq":1}`
	if req.url != testBaseURL+"/v2/users/u1/messages" || req.body != want {
		t.Fatalf("request = %+v\nwant body %s", req, want)
	}
}

func TestSendSucceedsWhateverTheResponse(t *testing.T) {
	tests := []struct {
		body string
		want SentMessage
	}{
		{``, SentMessage{}},
		{`{"id":123,"ext_info":{"ref_idx":"REFIDX_a"}}`, SentMessage{MsgIdx: "REFIDX_a"}},
	}
	reqs := map[string]MessageRequest{
		"active":          {Message: message.Text("hi")},
		"reply by msg id": {Message: message.Text("hi"), MsgID: "m1", MsgSeq: 1},
	}
	for _, tt := range tests {
		for name, req := range reqs {
			t.Run(name+" "+tt.body, func(t *testing.T) {
				c, f := okClient(tt.body)
				group, err := c.SendGroupMessage(t.Context(), "g1", req)
				if err != nil || group != tt.want {
					t.Fatalf("SendGroupMessage = %+v, %v, want %+v", group, err, tt.want)
				}
				if n := len(f.apiRequests()); n != 1 {
					t.Fatalf("%d API requests, want 1", n)
				}
			})
		}
	}
}
