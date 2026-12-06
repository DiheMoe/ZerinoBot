package flow

import (
	"testing"
	"time"

	zerino "github.com/DiheMoe/ZerinoBot"
)

func FuzzClassify(f *testing.F) {
	for _, s := range []string{
		"{",
		`{"name":"register","step":1,"retries":0,"deadline":"2100-01-01T00:00:00Z","lease_until":"0001-01-01T00:00:00Z","lease_owner":"","data":{"Name":"","Age":0}}`,
		`{"name":"register","step":3,"retries":0,"deadline":"2100-01-01T00:00:00Z","lease_until":"0001-01-01T00:00:00Z","lease_owner":"","data":{"Name":"","Age":0}}`,
		`{"name":"register","step":1,"retries":0,"deadline":"2100-01-01T00:00:00Z","data":{"Name":1}}`,
		`{"name":"steps","step":2,"retries":0,"deadline":"2100-01-01T00:00:00Z","data":{}}`,
		`{"name":"signup","step":1,"retries":0,"deadline":"2100-01-01T00:00:00Z","data":{}}`,
		`{"name":"register","step":0,"retries":0,"deadline":"2100-01-01T00:00:00Z","lease_until":"2100-01-01T00:00:00Z","lease_owner":"A","data":{}}`,
		`{"name":"register","step":1,"retries":2,"deadline":"2000-01-01T00:00:00Z","data":{}}`,
	} {
		f.Add([]byte(s))
	}
	next := func(*zerino.Ctx, *struct{}) (Action, error) { return Next, nil }
	e := NewEngine()
	StartHandler(e, New[struct{}]("register").Step(next).Step(next))
	now := time.Date(2050, 1, 1, 0, 0, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, raw []byte) {
		st, cf, s := e.classify(raw, now)
		if (s == idleTimedOut || s == awaitingAnswer) && (cf == nil || !cf.valid(st)) {
			t.Fatalf("classify(%q) = status %d with flow %v and step %d, want a registered flow and a step in range", raw, s, cf, st.Step)
		}
	})
}
