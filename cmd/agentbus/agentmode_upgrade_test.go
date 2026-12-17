package main

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// A data folder of 0.6.14 (0.6.15 step 0): its agents name no mode, and the
// mode is on each session's workspace. The first start of this build gives
// each agent the mode of its latest session (the one used last), and one
// with no session copy; existing workspaces keep theirs. A later start
// changes nothing, whatever the record says then.
func TestUpgradeGivesAgentsTheirLatestSessionsMode(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	svc := startService(t, home, "http://127.0.0.1:1")
	svc.stop()

	// What 0.6.14 left: agents with no mode, and no mark that the upgrade ran.
	db, err := sql.Open("sqlite", filepath.Join(home, settings.DBFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM meta WHERE key = 'agent_modes'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	sdb, err := settings.OpenDB(filepath.Join(home, settings.DBFile), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []ids.AgentID{"a_lead", "a_worker", "a_idle"} {
		b, _ := json.Marshal(map[string]any{"id": id, "name": string(id), "harness": "claude", "access": "subscription",
			"created": time.Now().UTC(), "updated": time.Now().UTC()})
		if err := sdb.SetAgent(settings.AgentRow{ID: string(id), Data: b}, []string{string(id)}); err != nil {
			t.Fatal(err)
		}
	}
	sdb.Close()
	st, err := store.Open(filepath.Join(home, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	add := func(e event.Event) {
		t.Helper()
		at = at.Add(time.Millisecond)
		e.Time = at
		if _, _, err := st.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	workspace := func(id, mode string, sandbox bool) {
		add(event.Event{ID: "wc_" + id, Kind: event.WorkspaceCreated, Workspace: id, FolderRef: "fld_0123456789abcdef", Sandbox: &sandbox, Mode: mode})
	}
	session := func(id, ws string, agent ids.AgentID) {
		add(event.Event{ID: "sc_" + id, Kind: event.SessionCreated, Session: id, Workspace: ws})
		if _, err := st.SetSessionAgent(ids.SessionID(id), agent, "claude", at); err != nil {
			t.Fatal(err)
		}
	}
	workspace("ws_0000000000000001", store.ModeDirect, false)
	workspace("ws_0000000000000002", store.ModeCopy, true)
	workspace("ws_0000000000000003", "", true) // from before 0.6.14: copy
	// a_lead: a Copy session bound last, but its Direct session used last.
	session("s_lead_direct", "ws_0000000000000001", "a_lead")
	session("s_lead_copy", "ws_0000000000000002", "a_lead")
	add(event.Event{ID: "sr_lead", Kind: event.SessionRenamed, Session: "s_lead_direct", Title: "again"})
	// a_worker: one session, in a workspace from before 0.6.14.
	session("s_worker", "ws_0000000000000003", "a_worker")
	st.Close()

	modes := func() map[ids.AgentID]string {
		t.Helper()
		sdb, err := settings.OpenDB(filepath.Join(home, settings.DBFile), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer sdb.Close()
		// The stored rows, not agents.Store.List, which answers an agent with
		// no mode as the default.
		rows, err := sdb.Agents()
		if err != nil {
			t.Fatal(err)
		}
		out := map[ids.AgentID]string{}
		for _, r := range rows {
			if r.Removed || len(r.Data) == 0 {
				continue
			}
			var a agents.Agent
			if err := json.Unmarshal(r.Data, &a); err != nil {
				t.Fatal(err)
			}
			out[a.ID] = a.Mode
		}
		return out
	}
	if m := modes(); m["a_lead"] != "" || m["a_idle"] != "" {
		t.Fatalf("the test needs agents with no mode before the upgrade: %v", m)
	}

	svc = startService(t, home, "http://127.0.0.1:1")
	svc.stop()
	want := map[ids.AgentID]string{"a_lead": settings.ModeDirect, "a_worker": settings.ModeCopy, "a_idle": agents.DefaultMode}
	got := modes()
	for id, m := range want {
		if got[id] != m {
			t.Errorf("after the upgrade, %s: mode %q, want %q", id, got[id], m)
		}
	}
	st, err = store.Open(filepath.Join(home, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	if w, _, err := st.Workspace("ws_0000000000000002"); err != nil || w.Mode != store.ModeCopy {
		t.Errorf("a workspace's mode after the upgrade: %q %v, want copy kept", w.Mode, err)
	}
	// The record changes before the next start: a_idle gets a Direct
	// session, used last. The upgrade has run, so it gives nothing.
	session("s_idle", "ws_0000000000000001", "a_idle")
	st.Close()
	svc = startService(t, home, "http://127.0.0.1:1")
	svc.stop()
	if again := modes(); again["a_idle"] != agents.DefaultMode || again["a_lead"] != settings.ModeDirect {
		t.Errorf("a second start changed the modes: %v", again)
	}
}
