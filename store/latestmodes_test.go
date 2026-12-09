package store

import (
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

// 0.6.15 step 0: the upgrade gives each agent the mode of its latest
// session. Latest is the session used last (its newest event), not the one
// bound to the agent last, and the mode is its workspace's, an older
// workspace.created that names only sandbox included. A session whose
// workspace the record does not hold is passed over for the agent's next.
func TestLatestSessionModes(t *testing.T) {
	s := newStore(t)
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	add := func(e event.Event) {
		t.Helper()
		at = at.Add(time.Second)
		e.Time = at
		if _, _, err := s.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	workspace := func(id, mode string, sandbox bool) {
		add(event.Event{ID: "wc_" + id, Kind: event.WorkspaceCreated, Workspace: id, FolderRef: "fld_0123456789abcdef", Sandbox: &sandbox, Mode: mode})
	}
	session := func(id, ws string, agent ids.AgentID) {
		add(event.Event{ID: "sc_" + id, Kind: event.SessionCreated, Session: id, Workspace: ws})
		if _, err := s.SetSessionAgent(ids.SessionID(id), agent, at); err != nil {
			t.Fatal(err)
		}
	}
	workspace("ws_direct", ModeDirect, false)
	workspace("ws_copy", ModeCopy, true)
	workspace("ws_sandbox", ModeSandbox, true)
	workspace("ws_old", "", true) // before 0.6.14: sandbox alone is copy

	// a_used: bound to a Direct session, then to a Copy one; the Direct one
	// is used after both, so it is the latest.
	session("s_direct", "ws_direct", "a_used")
	session("s_copy", "ws_copy", "a_used")
	add(event.Event{ID: "sr_direct", Kind: event.SessionRenamed, Session: "s_direct", Title: "again"})
	// a_last: the session bound last is also used last.
	session("s_one", "ws_direct", "a_last")
	session("s_two", "ws_sandbox", "a_last")
	// a_old: its one session's workspace is from before 0.6.14.
	session("s_old", "ws_old", "a_old")
	// a_gone: its latest session names a workspace the record does not hold.
	session("s_kept", "ws_sandbox", "a_gone")
	add(event.Event{ID: "sc_lost", Kind: event.SessionCreated, Session: "s_lost", Workspace: "ws_missing"})
	if _, err := s.SetSessionAgent("s_lost", "a_gone", at); err != nil {
		t.Fatal(err)
	}

	// a_back (review P1, 2026-12-08): used in a Copy session, then a Direct
	// one, then the Copy one again. The 0.6.14 upgrade bound both later, in
	// first-turn order (Copy, then Direct), so the Direct session's
	// session.agent is the newest event of either. It is not use: the Copy
	// session, used last, decides.
	add(event.Event{ID: "sc_back_copy", Kind: event.SessionCreated, Session: "s_back_copy", Workspace: "ws_copy"})
	add(event.Event{ID: "sc_back_direct", Kind: event.SessionCreated, Session: "s_back_direct", Workspace: "ws_direct"})
	add(event.Event{ID: "sr_back", Kind: event.SessionRenamed, Session: "s_back_copy", Title: "again"})
	for _, id := range []ids.SessionID{"s_back_copy", "s_back_direct"} {
		if _, err := s.SetSessionAgent(id, "a_back", at); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.LatestSessionModes()
	if err != nil {
		t.Fatal(err)
	}
	want := map[ids.AgentID]string{"a_back": ModeCopy, "a_used": ModeDirect, "a_last": ModeSandbox, "a_old": ModeCopy, "a_gone": ModeSandbox}
	for agent, mode := range want {
		if got[agent] != mode {
			t.Errorf("%s: mode %q, want %q", agent, got[agent], mode)
		}
	}
	if len(got) != len(want) {
		t.Errorf("modes for %d agents, want %d: %v", len(got), len(want), got)
	}
}
