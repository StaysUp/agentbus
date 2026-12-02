//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/store"
)

// Across processes, agentbus up and its built-in runner, each a process of its
// own: control marks every turn job of a session it made, and the runner's
// engine decides from that mark alone.
//
//   - A session AgentBus made, whose only turn was a shell line (no resume
//     id), takes its next message on an agent.
//   - That turn's result, delivered by an on into a session first seen from a
//     terminal with no resume id, ends failed with the reason, on the record.
//     Before, it ran with no history and nothing said so.
//   - POST /api/v0/turns on that terminal session queues the turn, which ends
//     failed with the reason. Before, it was 409 and nothing was recorded.
func TestXProcTerminalSessionTurnsEndFailed(t *testing.T) {
	bin := agentbusBinary(t)
	home := t.TempDir()
	connectFake(t, home, "claude")
	folder := realTemp(t)
	env := append(os.Environ(),
		"AGENTBUS_HOME="+home,
		"PATH="+fakeAgentDir(t, "claude")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"AGENTBUS_FAKE_AGENT=1",
		"ANTHROPIC_BASE_URL=", "OPENAI_BASE_URL=",
		"AGENTBUS_FAKE_STDOUT=done",
	)
	addr := freeAddr(t)
	up1 := startUp(t, bin, "up1", addr, env)
	x := &xproc{t: t, bin: bin, serverHome: home, base: "http://" + addr, tok: readToken(t, home)}
	t.Cleanup(func() { waitRunnerGone(t, home) })
	t.Cleanup(func() {
		if t.Failed() {
			for _, f := range []string{"service.log", "runner.log", "runner.out"} {
				b, _ := os.ReadFile(filepath.Join(home, "logs", f))
				t.Logf("%s:\n%s", f, b)
			}
		}
	})
	ended := func(turn string) (state, why string) {
		t.Helper()
		waitForN(t, "turn "+turn+" to end", 60*time.Second, func() bool {
			state, why = x.turnOf(turn)
			return state == "finished" || state == "failed" || state == "stopped"
		})
		return state, why
	}

	// A made session whose only turn is a shell line.
	code, line := x.startTurnX(map[string]any{"agent": "shell", "folder": folder, "prompt": "echo line-ran-first", "isolate": false})
	if code != http.StatusAccepted {
		t.Fatalf("the line: %d %+v", code, line)
	}
	if st, why := ended(line.Turn); st != "finished" {
		t.Fatalf("the line: %s %s", st, why)
	}
	made := line.Session
	_, raw := x.get("/api/v0/sessions/" + made)
	var sv struct {
		Session struct {
			Workspace string `json:"workspace"`
		} `json:"session"`
	}
	if json.Unmarshal(raw, &sv) != nil || sv.Session.Workspace == "" {
		t.Fatalf("the made session's workspace: %s", raw)
	}
	_, raw = x.get("/api/v0/workspaces/" + sv.Session.Workspace)
	var wv struct {
		FolderRef string `json:"folder_ref"`
		Machine   string `json:"machine"`
	}
	if json.Unmarshal(raw, &wv) != nil || wv.FolderRef == "" {
		t.Fatalf("the workspace: %s", raw)
	}

	// A session first seen from a terminal, in the same folder: its own
	// workspace, no session.created, and one claude run with no resume id.
	// It is written to control's record and the runner's, as a real one is
	// in both, with up and its runner stopped (each holds its record's lock).
	up1.stop(t)
	waitRunnerGone(t, home)
	no, exit := false, 0
	now := time.Now().UTC()
	for _, path := range []string{filepath.Join(home, "events.db"), filepath.Join(home, builtinDir, "events.db")} {
		st, err := store.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range []event.Event{
			{ID: "wc_term", Kind: event.WorkspaceCreated, Time: now, Workspace: "term", Folder: folder, FolderRef: wv.FolderRef, Machine: wv.Machine, Sandbox: &no},
			{ID: "evt_term_1", Kind: event.RunStarted, Time: now, Session: "term", Hold: "hold_term", Harness: "claude", Folder: folder, FolderRef: wv.FolderRef},
			{ID: "evt_term_2", Kind: event.RunEnded, Time: now, Session: "term", Hold: "hold_term", ExitCode: &exit},
		} {
			if _, _, err := st.Append(ev); err != nil {
				t.Fatal(err)
			}
		}
		st.Close()
	}
	startUp(t, bin, "up2", addr, env)

	// Every reply of the made session is delivered into the terminal one.
	if code, raw := x.post("/api/v0/ons", map[string]any{"event": "turn.completed",
		"filter": map[string]any{"session": made}, "session": "term"}); code/100 != 2 {
		t.Fatalf("POST /ons: %d %s", code, raw)
	}
	code, next := x.startTurnX(map[string]any{"session": made, "agent": "claude", "prompt": "what ran?"})
	if code != http.StatusAccepted {
		t.Fatalf("the agent's turn after the line: %d %+v", code, next)
	}
	if st, why := ended(next.Turn); st != "finished" {
		t.Fatalf("the made session's next message: %s %s, want finished", st, why)
	}

	const reason = "it was started from a terminal, not by AgentBus"
	var delivered []hearTurn
	waitForN(t, "the result delivered into the terminal session", 60*time.Second, func() bool {
		delivered = x.heard("term", next.Turn)
		return len(delivered) > 0
	})
	if st, why := ended(delivered[0].ID); st != "failed" || !strings.Contains(why, reason) {
		t.Fatalf("the result delivered into the terminal session: %s %q, want failed with the reason", st, why)
	}

	code, own := x.startTurnX(map[string]any{"session": "term", "agent": "claude", "prompt": "next"})
	if code != http.StatusAccepted || own.Turn == "" {
		t.Fatalf("POST /turns on the terminal session: %d %+v, want 202", code, own)
	}
	if st, why := ended(own.Turn); st != "failed" || !strings.Contains(why, reason) {
		t.Fatalf("the terminal session's turn: %s %q, want failed with the reason", st, why)
	}
}
