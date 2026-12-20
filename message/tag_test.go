package message_test

import (
	"net/url"
	"regexp"
	"strconv"
	"testing"

	"github.com/DiheMoe/ZerinoBot/message"
)

func TestTags(t *testing.T) {
	tests := []struct {
		name string
		got  string
		want string
	}{
		{"quote in text", message.CmdEnter(`say "hi" />`), `<qqbot-cmd-enter text="say%20%22hi%22%20%2F%3E" />`},
		{"quote in id", message.AtUser(`x" /><qqbot-at-everyone`), `<qqbot-at-user id="x%22%20%2F%3E%3Cqqbot-at-everyone" />`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Fatalf("tag = %s\nwant  %s", tt.got, tt.want)
			}
		})
	}
}

func FuzzCmdInput(f *testing.F) {
	f.Add("查天气 北京", "", false)
	f.Add(`a"b`, "<x>", true)
	f.Add("100%+1", "&amp;", false)
	tag := regexp.MustCompile(`^<qqbot-cmd-input text="([^"<>]*)"(?: show="([^"<>]*)")? reference="(true|false)" />$`)
	f.Fuzz(func(t *testing.T, text, show string, reference bool) {
		got := message.CmdInput(text, show, reference)
		m := tag.FindStringSubmatch(got)
		if m == nil {
			t.Fatalf("CmdInput(%q, %q, %v) = %q, not a single tag", text, show, reference, got)
		}
		if m[3] != strconv.FormatBool(reference) {
			t.Fatalf("CmdInput(%q, %q, %v) = %q, wrong reference", text, show, reference, got)
		}
		if show == "" && got != `<qqbot-cmd-input text="`+m[1]+`" reference="`+m[3]+`" />` {
			t.Fatalf("CmdInput(%q, %q, %v) = %q, want no show attribute", text, show, reference, got)
		}
		for _, attr := range []struct{ encoded, want string }{{m[1], text}, {m[2], show}} {
			for _, unescape := range []func(string) (string, error){url.PathUnescape, url.QueryUnescape} {
				if s, err := unescape(attr.encoded); err != nil || s != attr.want {
					t.Fatalf("decoding %q = %q, %v, want %q", attr.encoded, s, err, attr.want)
				}
			}
		}
	})
}

func TestEscapeTagsDisablesPlatformTags(t *testing.T) {
	for _, tt := range []struct{ text, want string }{
		{"<qqbot-at-everyone />", "＜qqbot-at-everyone />"},
		{"大家好<QQBot-At-Everyone/>", "大家好＜QQBot-At-Everyone/>"},
		{`<qqbot-cmd-input text="x" /> 和 <qqbot-at-user id="u1" />`, `＜qqbot-cmd-input text="x" /> 和 ＜qqbot-at-user id="u1" />`},
		{"<@all> <@ABC123>", "＜@all> ＜@ABC123>"},
		{"<<@all>", "<＜@all>"},
		{"1<2 <b> <qqbot <qqbo", "1<2 <b> <qqbot <qqbo"},
		{`<faceType=1,faceId="111">`, `<faceType=1,faceId="111">`},
		{"结尾<", "结尾<"},
	} {
		if got := message.EscapeTags(tt.text); got != tt.want {
			t.Errorf("EscapeTags(%q) = %q, want %q", tt.text, got, tt.want)
		}
	}
}
