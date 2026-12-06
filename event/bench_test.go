package event_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/DiheMoe/ZerinoBot/event"
)

func BenchmarkDecode(b *testing.B) {
	benchmarkDecode(b, "group_at_message_quote.json")
}

func benchmarkDecode(b *testing.B, name string) {
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		b.Fatal(err)
	}
	var p event.Payload
	if err := json.Unmarshal(data, &p); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := event.Decode(&p); err != nil {
			b.Fatal(err)
		}
	}
}
