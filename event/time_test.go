package event_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/DiheMoe/ZerinoBot/event"
)

func TestTimeUnmarshalJSON(t *testing.T) {
	tests := []struct {
		name string
		json string
		want time.Time // 零值表示格式不对
	}{
		{"unparsable string", `"昨天"`, time.Time{}},
		{"milliseconds", `1784570534000`, time.Time{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := event.Time{Time: time.Unix(1, 0)}
			if err := json.Unmarshal([]byte(tt.json), &got); err != nil {
				t.Fatalf("Unmarshal returned %v", err)
			}
			if got.Time != tt.want {
				t.Fatalf("Unmarshal(%s) = %v, want %v", tt.json, got, tt.want)
			}
		})
	}
}
