package store

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// A session's agent is stored once: the first call decides, and a later
// call naming another agent reads the first one back and stores nothing.
func TestSetSessionAgentFirstDecides(t *testing.T) {
	s := newStore(t)
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	if a, found, err := s.SessionAgent("s1"); err != nil || found || a != "" {
		t.Fatalf("a session with none: %q %v %v", a, found, err)
	}
	if got, err := s.SetSessionAgent("s1", "a_one", "claude", now); err != nil || got != "a_one" {
		t.Fatalf("first: %q %v", got, err)
	}
	if got, err := s.SetSessionAgent("s1", "a_two", "codex", now); err != nil || got != "a_one" {
		t.Fatalf("second: %q %v, want the first agent", got, err)
	}
	if a, found, err := s.SessionAgent("s1"); err != nil || !found || a != "a_one" {
		t.Fatalf("read: %q %v %v", a, found, err)
	}
	if n := countKind(t, s, event.SessionAgent); n != 1 {
		t.Fatalf("%d session.agent events, want 1", n)
	}
	if a, found, _ := s.SessionAgent("s2"); found || a != "" {
		t.Fatalf("another session: %q", a)
	}
}

func countKind(t *testing.T, s *Store, kind event.Kind) int {
	t.Helper()
	recs, err := s.After(0, Filter{}, 10000)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range recs {
		var e event.Event
		if err := json.Unmarshal(r.Data, &e); err != nil {
			t.Fatal(err)
		}
		if e.Kind == kind {
			n++
		}
	}
	return n
}
