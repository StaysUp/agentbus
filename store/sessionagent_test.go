package store

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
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

// The upgrade gives each older session the agent of its latest turn on an
// agent: its saved agent, else the harness it named alone. A command line's
// turn is no agent's, a session already given one keeps it, and a session
// with no turn on an agent gets none. A second run writes nothing, and the
// sessions keep their place in the list (a session's agent is no activity).
func TestMigrateSessionAgents(t *testing.T) {
	s := newStore(t)
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	turn := func(session, turn, harness string, agent ids.AgentID) {
		t.Helper()
		at = at.Add(time.Minute)
		mustAppend(t, s, event.Event{ID: "ts-" + turn, Kind: event.TurnStarted, Time: at, Session: session, Turn: turn, Harness: harness, AgentID: agent})
	}
	turn("saved", "t1", "claude", "a_first")
	turn("saved", "t2", "codex", "a_latest")
	turn("saved", "t3", "shell", "")
	turn("harness", "t4", "codex", "")
	turn("commands", "t5", "shell", "")
	turn("bound", "t6", "claude", "a_old")
	if _, err := s.SetSessionAgent("bound", "a_kept", "claude", at); err != nil {
		t.Fatal(err)
	}
	before, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	later := at.Add(24 * time.Hour)
	n, err := s.MigrateSessionAgents(later)
	if err != nil || n != 2 {
		t.Fatalf("migrated %d %v, want 2", n, err)
	}
	for session, want := range map[ids.SessionID]ids.AgentID{"saved": "a_latest", "harness": "codex", "bound": "a_kept", "commands": ""} {
		a, found, err := s.SessionAgent(session)
		if err != nil || found != (want != "") || a != want {
			t.Errorf("%s: %q %v %v, want %q", session, a, found, err, want)
		}
	}
	if n, err := s.MigrateSessionAgents(later); err != nil || n != 0 {
		t.Fatalf("second run: %d %v, want nothing written", n, err)
	}
	if n := countKind(t, s, event.SessionAgent); n != 3 {
		t.Fatalf("%d session.agent events, want 3", n)
	}
	after, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	last := map[string]time.Time{}
	for _, x := range before.Sessions {
		last[x.ID] = x.Last
	}
	for _, x := range after.Sessions {
		if !x.Last.Equal(last[x.ID]) {
			t.Errorf("%s moved in the list: last %v, was %v", x.ID, x.Last, last[x.ID])
		}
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
