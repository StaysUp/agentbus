package store

import (
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

// A session's row shows the session's own agent, never one worked out from
// its turns: a command session reads shell, an agent's session reads its
// agent whatever ! lines ran in it, even before the agent's first turn, and a
// session with no agent set reads empty, whatever its turns ran.
func TestSessionRowReadsItsOwnAgent(t *testing.T) {
	s := newStore(t)
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	turn := func(session, turn, h string, agent ids.AgentID) {
		t.Helper()
		at = at.Add(time.Minute)
		e := event.Event{ID: "ts-" + turn, Kind: event.TurnStarted, Time: at, Session: session, Turn: turn, Harness: h, AgentID: agent}
		if h == "shell" {
			e.Continuity = "none"
		}
		mustAppend(t, s, e)
	}
	// run_command's session: made with agent shell, its turn a command.
	if _, err := s.SetSessionAgent("cmd", "shell", "shell", at); err != nil {
		t.Fatal(err)
	}
	turn("cmd", "t1", "shell", "shell")
	// A person's Claude session, made on its agent; so far only ! lines ran.
	if _, err := s.SetSessionAgent("chat", "a_claude", "claude", at); err != nil {
		t.Fatal(err)
	}
	turn("chat", "t2", "shell", "shell")
	turn("chat", "t3", "shell", "shell")
	// No agent set: its turn ran codex, which the row does not read.
	turn("none", "t4", "codex", "")

	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ session, agent, id string }{
		{"cmd", "shell", "shell"},
		{"chat", "claude", "a_claude"},
		{"none", "", ""},
	} {
		x := session(t, snap, c.session)
		if x.Harness != c.agent || x.AgentID != c.id || x.FirstAgent != c.agent || x.FirstAgentID != c.id {
			t.Errorf("%s: agent %q (%q), first %q (%q); want %q (%q)", c.session, x.Harness, x.AgentID, x.FirstAgent, x.FirstAgentID, c.agent, c.id)
		}
		h, err := s.SessionHarness(c.session)
		if err != nil || h != c.agent {
			t.Errorf("%s: SessionHarness %q %v, want %q", c.session, h, err, c.agent)
		}
	}
}
