package keyed

import (
	"strconv"
	"testing"
)

func TestFIFOReusesItsArrayWhileNeverEmpty(t *testing.T) {
	var f fifo
	f.push("first")
	want := "first"
	for i := range 10000 {
		f.push(strconv.Itoa(i))
		if got := f.pop(); got != want {
			t.Fatalf("pop %d = %q, want %q", i, got, want)
		}
		want = strconv.Itoa(i)
	}
	if c := cap(f.items); c > 4 {
		t.Fatalf("cap = %d after 10000 pushes with at most 2 queued, want at most 4", c)
	}
}
