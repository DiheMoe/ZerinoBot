package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"
)

func streamPlatform(responses ...string) func(*http.Request, string) *http.Response {
	var mu sync.Mutex
	n := 0
	return tokenOK(func(*http.Request, string) *http.Response {
		mu.Lock()
		defer mu.Unlock()
		n++
		switch {
		case n > len(responses):
			return respond(http.StatusTeapot, `{"message":"unexpected request"}`)
		case responses[n-1] == "ok":
			return respond(http.StatusOK, fmt.Sprintf(`{"id":"stream-1","ext_info":{"ref_idx":"REFIDX_%d"}}`, n))
		case responses[n-1] == "bad gateway":
			return respond(http.StatusBadGateway, ``)
		}
		return respond(http.StatusOK, responses[n-1])
	})
}

func chunks(t *testing.T, f *fakeTransport) []streamChunk {
	t.Helper()
	var out []streamChunk
	for _, r := range f.apiRequests() {
		if r.url != testBaseURL+"/v2/users/u1/stream_messages" {
			t.Fatalf("request to %s, want the stream endpoint", r.url)
		}
		var req streamChunk
		if err := json.Unmarshal([]byte(r.body), &req); err != nil {
			t.Fatal(err)
		}
		out = append(out, req)
	}
	return out
}

func chunk(state, index int, content, streamID string) streamChunk {
	return streamChunk{
		InputMode:   inputModeReplace,
		InputState:  state,
		Index:       index,
		ContentType: StreamText,
		ContentRaw:  content,
		MsgID:       "m1",
		StreamMsgID: streamID,
		MsgSeq:      3,
	}
}

func newStream(t *testing.T, c *Client, opts StreamOptions) *Stream {
	t.Helper()
	s, err := c.NewC2CStream("u1", opts)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func checkChunks(t *testing.T, f *fakeTransport, want []streamChunk) {
	t.Helper()
	if got := chunks(t, f); !slices.Equal(got, want) {
		t.Fatalf("chunks = %+v\nwant %+v", got, want)
	}
}

func TestStream(t *testing.T) {
	c, f := newTestClient(streamPlatform("ok", "ok", "ok"))
	s := newStream(t, c, StreamOptions{ContentType: StreamText, MsgID: "m1", MsgSeq: 3})
	ctx := t.Context()
	if err := s.Write(ctx, "你"); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, "好"); err != nil {
		t.Fatal(err)
	}
	sent, err := s.Finish(ctx)
	if err != nil || sent.ID != "stream-1" || sent.MsgIdx != "REFIDX_3" {
		t.Fatalf("Finish = %+v, %v, want the response to the last chunk", sent, err)
	}
	if err := s.Write(ctx, "！"); !errors.Is(err, ErrStreamFinished) {
		t.Fatalf("Write after Finish = %v, want ErrStreamFinished", err)
	}
	if _, err := s.Finish(ctx); !errors.Is(err, ErrStreamFinished) {
		t.Fatalf("Finish after Finish = %v, want ErrStreamFinished", err)
	}
	wantBodies := []string{
		`{"input_mode":"replace","input_state":1,"index":0,"content_type":"text","content_raw":"你","msg_id":"m1","msg_seq":3}`,
		`{"input_mode":"replace","input_state":1,"index":1,"content_type":"text","content_raw":"你好","msg_id":"m1","stream_msg_id":"stream-1","msg_seq":3}`,
		`{"input_mode":"replace","input_state":10,"index":2,"content_type":"text","content_raw":"你好","msg_id":"m1","stream_msg_id":"stream-1","msg_seq":3}`,
	}
	var gotBodies []string
	for _, r := range f.apiRequests() {
		if r.method != http.MethodPost || r.url != testBaseURL+"/v2/users/u1/stream_messages" {
			t.Fatalf("request = %+v, want POST stream endpoint", r)
		}
		gotBodies = append(gotBodies, r.body)
	}
	if !slices.Equal(gotBodies, wantBodies) {
		t.Fatalf("bodies = %q\nwant %q", gotBodies, wantBodies)
	}
}

func TestStreamResendsFailedChunks(t *testing.T) {
	c, f := newTestClient(streamPlatform("bad gateway", `{}`, "ok", "bad gateway", "bad gateway", "ok"))
	s := newStream(t, c, StreamOptions{ContentType: StreamText, MsgID: "m1", MsgSeq: 3})
	ctx := t.Context()
	var apiErr *Error
	if err := s.Write(ctx, "a"); !errors.As(err, &apiErr) || apiErr.HTTPStatus != http.StatusBadGateway {
		t.Fatalf("first Write = %v, want HTTP 502", err)
	}
	if err := s.Write(ctx, ""); err == nil {
		t.Fatal("second Write without stream id = nil, want an error")
	}
	if err := s.Write(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, "c"); err == nil {
		t.Fatal("fourth Write = nil, want an error")
	}
	if _, err := s.Finish(ctx); err == nil {
		t.Fatal("first Finish = nil, want an error")
	}
	if _, err := s.Finish(ctx); err != nil {
		t.Fatal(err)
	}
	checkChunks(t, f, []streamChunk{
		chunk(inputStateGenerating, 0, "a", ""),
		chunk(inputStateGenerating, 0, "a", ""),
		chunk(inputStateGenerating, 0, "ab", ""),
		chunk(inputStateGenerating, 1, "abc", "stream-1"),
		chunk(inputStateFinished, 1, "abc", "stream-1"),
		chunk(inputStateFinished, 1, "abc", "stream-1"),
	})
}
