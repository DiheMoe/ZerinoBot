package api

import (
	"strings"
	"testing"
	"time"
)

func TestListJoinRequestsApplyAt(t *testing.T) {
	tests := []struct {
		name    string
		applyAt string
		wantErr bool
	}{
		{"RFC 3339", `"2025-06-15T14:30:00+08:00"`, false},
		{"unix seconds", `1749969000`, true},
		{"free text", `"昨天下午"`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := okClient(`{"list":[{"join_request_id":"r1","apply_at":` + tt.applyAt + `}],"next_cursor":""}`)
			page, err := c.ListJoinRequests(t.Context(), "g1", "", 0)
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "is not an RFC 3339 string") {
					t.Fatalf("ListJoinRequests = %+v, %v, want an error about apply_at", page, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := time.Date(2025, 6, 15, 6, 30, 0, 0, time.UTC)
			if len(page.Items) != 1 || !page.Items[0].ApplyAt.Equal(want) {
				t.Fatalf("items = %+v, want one request applied at %v", page.Items, want)
			}
		})
	}
}
