//go:build integration

package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// ownLoginHome is the HOME a turn of claude runs with on a compute runner
// (Personal false, homes of its own), on its tool's own login or on a key,
// and the runner's real home. after: the turn continues a session whose first
// turn ran on claude's own login.
func ownLoginHome(t *testing.T, ownLogin bool, access, standIn string, after bool) (got, home string) {
	t.Helper()
	home, data, copies := realDir(t), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	path := filepath.Join(t.TempDir(), settings.PolicyFile)
	writePerm(t, path, "")
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	out := filepath.Join(t.TempDir(), "home")
	e, err := New(Config{TurnTempRoot: testTurnTempRoot(t), TurnTempOwner: "test", Store: st, BaseURL: "http://127.0.0.1:1", ToolsFiles: t.TempDir(), Settings: settings.NewFiles(filepath.Dir(path)),
		Homes: filepath.Join(copies, "homes"), HomesMade: filepath.Join(data, "homes-made"),
		Wire: func(string, string, Access) (Launch, error) {
			return Launch{Path: "/bin/sh", Args: []string{"-c", `printf %s "$HOME" > "$1"`, "sh", out}, Env: os.Environ()}, nil
		},
		Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.StopAll)
	folder := realDir(t)
	req := Request{Harness: "claude", Folder: folder, Prompt: "hi", Access: access,
		OwnLogin: ownLogin, StandIn: standIn, Token: "abt_turn", APIURL: "http://127.0.0.1:1"}
	if after {
		// The first turn ran on claude's own login, in the real home: it
		// made no home of the session's.
		for _, ev := range []event.Event{
			{ID: "e1", Kind: event.TurnStarted, Session: "s0000001", Turn: "t_first", Harness: "claude", Folder: folder, Text: "first"},
			{ID: "e2", Kind: event.RunEnded, Session: "s0000001", Turn: "t_first", Harness: "claude", Folder: folder, ResumeID: "resume-in-the-real-home"},
		} {
			if _, _, err := st.Append(ev); err != nil {
				t.Fatal(err)
			}
		}
		req.Session, req.Made = "s0000001", true
	}
	turn, err := e.Start(req)
	if err != nil {
		t.Fatal(err)
	}
	turn.Ended()
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("the turn wrote no HOME: %v", err)
	}
	return string(b), home
}

// An own-login turn on a compute runner runs in the real home of the runner's
// user: there is no clean home there for it. A key turn on the same runner
// runs in a clean home of the session's, as it did before 0.6.11.
func TestOwnLoginTurnRunsInTheRealHome(t *testing.T) {
	if got, home := ownLoginHome(t, true, "", "", false); got != home {
		t.Errorf("an own-login turn: HOME %s, want the real home %s", got, home)
	}
	if got, home := ownLoginHome(t, false, "api", "abs_standin", false); got == home || !strings.Contains(got, "homes") {
		t.Errorf("a key turn: HOME %s, want a clean home of the session's, not the real home %s", got, home)
	}
}

// A key turn on a compute runner that continues a session whose first turn
// ran on the tool's own login runs in a clean home of the session's, made for
// it, as every key turn there does: never in the real home (review of 0.6.11
// slice 5, 2026-12-03).
func TestKeyTurnAfterOwnLoginGetsItsHome(t *testing.T) {
	if got, home := ownLoginHome(t, false, "api", "abs_standin", true); got == home || !strings.Contains(got, "homes") {
		t.Fatalf("a key turn after an own-login turn: HOME %s, want a clean home of the session's, not the real home %s", got, home)
	}
}
