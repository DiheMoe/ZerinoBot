package api

import (
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

func TestRetryAfterAcceptsSecondsAndHTTPDates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		for _, tc := range []struct {
			header string
			want   time.Duration
		}{
			{"3", 3 * time.Second},
			{now.Add(5 * time.Second).UTC().Format(http.TimeFormat), 5 * time.Second},
			{now.Add(-time.Minute).UTC().Format(http.TimeFormat), 0},
			{"", 0},
			{"soon", 0},
		} {
			if got := retryAfter(tc.header); got != tc.want {
				t.Errorf("retryAfter(%q) = %v, want %v", tc.header, got, tc.want)
			}
		}
	})
}
