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

// Once, at open, a command session from before 0.6.15 (one an agent's turn
// asked for, run_command, whose first turn ran a command) gets agent shell.
// Nothing else gets one: a person's chat with only ! lines, and a record from
// before 0.6.10 that names its agent on a run or a registration only, stay
// without one, so a first agent's turn sets theirs. A session given one keeps
// it. The meta mark makes it run once: a second open writes nothing, and a
// session made after it is never read from its turns.
func TestMigrateCommandSessions(t *testing.T) {
	s := newStore(t)
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	add := func(e event.Event) {
		t.Helper()
		at = at.Add(time.Minute)
		e.Time = at
		mustAppend(t, s, e)
	}
	// run_command's session: an agent's turn token opened it and asked its turn.
	asker := &event.Origin{Kind: event.OriginAsked, Session: "builder", Turn: "t0"}
	add(event.Event{ID: "sc-cmd", Kind: event.SessionCreated, Session: "cmd", Workspace: "ws_1", Origin: &event.Origin{Session: "builder"}})
	add(event.Event{ID: "ts-1", Kind: event.TurnStarted, Session: "cmd", Turn: "t1", Harness: "shell", AgentID: "shell", Continuity: "none", Origin: asker})
	// An older run_command session with no session.created: its turn was asked.
	add(event.Event{ID: "ts-5", Kind: event.TurnStarted, Session: "cmd2", Turn: "t5", Harness: "shell", Continuity: "none", Origin: asker})
	// A person's chat whose only turns so far are ! lines.
	add(event.Event{ID: "sc-bang", Kind: event.SessionCreated, Session: "bang", Workspace: "ws_1"})
	add(event.Event{ID: "ts-6", Kind: event.TurnStarted, Session: "bang", Turn: "t6", Harness: "shell", AgentID: "shell", Continuity: "none"})
	add(event.Event{ID: "sr-old", Kind: event.SessionRegistered, Session: "old", Harness: "claude", Folder: "/o"})
	add(event.Event{ID: "ts-2", Kind: event.TurnStarted, Session: "chat", Turn: "t2", Harness: "claude", AgentID: "a_claude"})
	add(event.Event{ID: "ts-3", Kind: event.TurnStarted, Session: "chat", Turn: "t3", Harness: "shell", Continuity: "none"})
	if _, err := s.MigrateSessionAgents(at); err != nil {
		t.Fatal(err)
	}
	n, err := s.MigrateCommandSessions(at)
	if err != nil || n != 2 {
		t.Fatalf("migrated %d %v, want 2 (cmd, cmd2)", n, err)
	}
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"cmd": "shell", "cmd2": "shell", "old": "", "chat": "claude", "bang": ""} {
		if x := session(t, snap, id); x.Harness != want {
			t.Errorf("%s: agent %q, want %q", id, x.Harness, want)
		}
	}
	// Done: a session made since, with only a command run, is not read from
	// its turn, and nothing more is written.
	add(event.Event{ID: "ts-4", Kind: event.TurnStarted, Session: "later", Turn: "t4", Harness: "shell", Continuity: "none"})
	before := countKind(t, s, event.SessionAgent)
	if n, err := s.MigrateCommandSessions(at); err != nil || n != 0 {
		t.Fatalf("second open: %d %v, want nothing written", n, err)
	}
	if after := countKind(t, s, event.SessionAgent); after != before {
		t.Fatalf("second open wrote %d session.agent events", after-before)
	}
	if _, found, _ := s.SessionAgent("later"); found {
		t.Error("a session made after the upgrade was given an agent from its turns")
	}
}
