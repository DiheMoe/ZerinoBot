package event_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/DiheMoe/ZerinoBot/event"
)

const pitiful = `<faceType=1,faceId="111",ext="eyJ0ZXh0Ijoi5Y+v5oCcIn0=">`

const heart = `<faceType=1,faceId="66",ext="eyJ0ZXh0Ijoi54ix5b+DIn0=">`

const typedPrefix = "我打了 <faceType= 这几个字，然后发了" + pitiful + "结束"

func TestFaces(t *testing.T) {
	want := []event.Face{{Type: 1, ID: "111", Text: "可怜", Raw: pitiful}}
	if got := event.Faces(pitiful); !slices.Equal(got, want) {
		t.Errorf("Faces(%q) = %+v, want %+v", pitiful, got, want)
	}
}

func FuzzFaces(f *testing.F) {
	for _, s := range []string{
		"",
		"你好",
		pitiful,
		"早" + pitiful + "安" + heart + "<faceType=1",
		`<faceType=x,faceId=,ext="!",>`,
		"<faceType=>",
		"<faceType=1,<faceType=2>",
		typedPrefix,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, content string) {
		faces := event.Faces(content)
		var raws []string
		got := event.ReplaceFaces(content, func(face event.Face) string {
			raws = append(raws, face.Raw)
			return face.Raw
		})
		if got != content {
			t.Fatalf("ReplaceFaces(%q) returning Raw = %q, want the input unchanged", content, got)
		}
		if (faces == nil) != (len(raws) == 0) {
			t.Fatalf("Faces(%q) = %v, but ReplaceFaces called f %d times", content, faces, len(raws))
		}
		if len(raws) != len(faces) {
			t.Fatalf("ReplaceFaces saw %d faces, Faces returned %d", len(raws), len(faces))
		}
		for i, face := range faces {
			if face.Raw != raws[i] {
				t.Fatalf("face %d: Faces Raw = %q, ReplaceFaces Raw = %q", i, face.Raw, raws[i])
			}
			if !strings.HasPrefix(face.Raw, "<faceType=") || strings.Count(face.Raw, "<") != 1 || strings.IndexByte(face.Raw, '>') != len(face.Raw)-1 {
				t.Fatalf("face %d: Raw = %q is not a single tag that starts with <faceType= and ends at its first >", i, face.Raw)
			}
		}
	})
}
