//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// A copy whose work is applied is put away by itself, through control and a
// separate runner: control's built-in on queues the put-away when the apply is
// recorded, it comes due after the quiet time ([workspaces]
// put_away_after_minutes, 1 here), control reads the record and lets the
// runner holding the copy remove it, and the record says so. The person's
// folder keeps the applied work, and the next turn makes a fresh copy. The
// quiet time passes on control's clock (AGENTBUS_TEST_CLOCK_SKEW_FILE), which
// the put-away's due time is read against, not the machine's: a minute the
// test does not wait.
func TestXProcSettledCopyIsPutAway(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	x := &xproc{t: t, bin: agentbusBinary(t), serverHome: t.TempDir()}
	// The quiet time is the person's setting, stored before control starts.
	seedPolicy(t, x.serverHome, "[workspaces]\nput_away_after_minutes = 1\n")
	loginFake(t)
	clock := filepath.Join(t.TempDir(), "clock")
	env := append(ownEnv(t).Environ(), "AGENTBUS_HOME="+x.serverHome, "AGENTBUS_TEST_CLOCK_SKEW_FILE="+clock)
	addr := x.spawn(t, "server", []string{"server", "-listen", "127.0.0.1:0", "-replay=false"}, env, reListening)
	x.base, x.tok = "http://"+addr, readToken(t, x.serverHome)
	x.setAgentEnv("ABTEST_FAKE_WRITE=session.txt=session\n",
		`ABTEST_FAKE_STDOUT={"type":"result","session_id":"putaway-test","result":"done"}`)
	code, raw := x.get("/api/v0/settings/permissions")
	var p struct {
		Workspaces struct {
			Minutes int `json:"put_away_after_minutes"`
		} `json:"workspaces"`
	}
	if code != 200 || json.Unmarshal(raw, &p) != nil || p.Workspaces.Minutes != 1 {
		t.Fatalf("settings: %d %s", code, raw)
	}
	runnerHome := t.TempDir()
	signInRunner(t, x.base, x.tok, runnerHome, "far")
	fakeDir := fakeAgentDir(t)
	runnerEnv := append(ownEnv(t).Environ(), runnerFolderEnv(runnerHome),
		"PATH="+fakeDir+string(os.PathListSeparator)+ownEnv(t).Getenv("PATH"),
		"ABTEST_FAKE_AGENT=1", "ANTHROPIC_BASE_URL=", "OPENAI_BASE_URL=", "CODEX_HOME="+t.TempDir())
	runnerEnv = append(runnerEnv, x.agentEnv...)
	x.spawn(t, "runner:far", []string{"runner", "-server", x.base, "-name", "far", "-folder", folder, "-replay=false"}, runnerEnv, reRunnerReady)
	x.waitFolders(1)
	f := x.folders()[0]
	code, raw = x.post("/api/v0/workspaces", map[string]any{"machine": f.Machine, "folder_ref": f.Ref})
	var ws struct {
		Workspace string `json:"workspace"`
	}
	if code != 201 || json.Unmarshal(raw, &ws) != nil {
		t.Fatalf("workspace: %d %s", code, raw)
	}
	code, raw = x.post("/api/v0/sessions", map[string]any{"workspace": ws.Workspace})
	var session struct {
		Session string `json:"session"`
	}
	if code != 201 || json.Unmarshal(raw, &session) != nil {
		t.Fatalf("session: %d %s", code, raw)
	}
	start := func() {
		t.Helper()
		code, turn := x.startTurnX(map[string]any{"session": session.Session, "agent": "claude", "prompt": "edit"})
		if code/100 != 2 {
			t.Fatalf("turn: %d %+v", code, turn)
		}
		waitFor(t, "the turn to finish", func() bool {
			code, raw := x.get("/api/v0/turns/" + turn.Turn)
			var state struct {
				Turn struct {
					State string `json:"state"`
				} `json:"turn"`
			}
			if code != 200 || json.Unmarshal(raw, &state) != nil {
				return false
			}
			if state.Turn.State == "failed" {
				t.Fatalf("turn failed: %s", raw)
			}
			return state.Turn.State == "completed"
		})
	}
	var putAway *event.PutAway // the closed workspace's last_action says why
	closed := func() bool {
		code, raw := x.get("/api/v0/workspaces/" + ws.Workspace)
		var w struct {
			Closed     *time.Time   `json:"closed"`
			LastAction *event.Event `json:"last_action"`
		}
		if code != 200 || json.Unmarshal(raw, &w) != nil {
			t.Fatalf("workspace: %d %s", code, raw)
		}
		if w.Closed != nil && w.LastAction != nil {
			putAway = w.LastAction.PutAway
		}
		return w.Closed != nil
	}
	start()
	applied := x.act(ws.Workspace, "apply", map[string]any{})
	if applied.Applied == nil || applied.Applied.Result != "applied" {
		t.Fatalf("apply: %+v", applied)
	}
	if closed() {
		t.Fatal("put away before its quiet time")
	}
	// The quiet time passes on control's clock. Nothing holds a lease now,
	// so the one step is no away for any (queue.ExtendLeasesWhenAway).
	moveClockOn(t, clock, time.Minute+time.Second)
	waitFor(t, "the settled copy to be put away", closed)
	// It came due the quiet time after the apply, by the record's times: a
	// wrong quiet time fails here, not only a slower test.
	if putAway == nil || putAway.Event != applied.ID || !putAway.Due.Equal(applied.Time.Add(time.Minute)) {
		t.Fatalf("put away %+v, want due a minute after the apply %s at %s", putAway, applied.ID, applied.Time)
	}
	if got, err := os.ReadFile(filepath.Join(folder, "session.txt")); err != nil || string(got) != "session\n" {
		t.Fatalf("folder after the put-away: %q %v", got, err)
	}
	start()
	if closed() {
		t.Fatal("the next turn did not make a fresh copy")
	}
}
