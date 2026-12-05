//go:build integration

package main

// A Copy workspace, control and a separate runner. t1 changes a.txt and is
// not applied. t2, a later turn of the same workspace, runs and its agent
// calls update_files. While t2 still runs, the person applies t1, then puts
// a.txt back by hand. t2 then writes d.txt and ends. Applying t2 should write
// only d.txt and keep the person's a.txt.
//
// TestApplyKeepsTheUndoAfterAnInTurnUpdate failed before #211 was fixed: the
// apply of t2 also wrote a.txt, with t1's content. TestApplyKeepsTheUndoWithoutAnUpdate
// is the same steps without update_files, and always passed.
//
// TestApplyKeepsTheUndoOfAFileTheUpdateImported adds b.txt: the person edits
// it before t2 asks, so the update imports that edit, and puts both files back
// before t2 is applied. Starting from the last apply's baseline alone writes the
// edit to b.txt again; the baseline is the folder as the update read it with
// t1's apply on top.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

func TestApplyKeepsTheUndoAfterAnInTurnUpdate(t *testing.T) { applyUndoScenario(t, true, false) }

func TestApplyKeepsTheUndoWithoutAnUpdate(t *testing.T) { applyUndoScenario(t, false, false) }

func TestApplyKeepsTheUndoOfAFileTheUpdateImported(t *testing.T) { applyUndoScenario(t, true, true) }

func applyUndoScenario(t *testing.T, update, imported bool) {
	dir := t.TempDir()
	reached, resume, taken := filepath.Join(dir, "reached"), filepath.Join(dir, "resume"), filepath.Join(dir, "taken")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		// The update's answer reaches the agent with its next model call.
		if strings.Contains(string(b), "AgentBus took your folder's changes") || strings.Contains(string(b), "Your folder had no changes to take in") {
			os.WriteFile(taken, []byte("seen"), 0o600)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, streamedReply)
	}))
	t.Cleanup(upstream.Close)

	t2 := []map[string]any{{"call": json.RawMessage(claudeMain("@PROMPT@"))}}
	if update {
		// update_files is one step: POST /api/v0/updates with the turn's token.
		t2 = append(t2, map[string]any{"post": "/api/v0/updates {}", "out": filepath.Join(dir, "asked")},
			map[string]any{"call": json.RawMessage(claudeMain("t2", "t1")), "until": taken})
	} else {
		t2 = append(t2, map[string]any{"call": json.RawMessage(claudeMain("t2", "t1"))})
	}
	t2 = append(t2,
		map[string]any{"files": reached}, // tells the test t2 got this far
		map[string]any{"wait": resume},
		map[string]any{"write": "d.txt=later\n"},
		map[string]any{"call": json.RawMessage(claudeMain("t2", "t1", "t2"))})
	steps := map[string]any{
		"t1": []map[string]any{{"write": "a.txt=ours\n"}},
		"t2": t2,
	}
	raw, _ := json.Marshal(steps)
	x := startServerEnv(t, []string{"AGENTBUS_TEST_UPSTREAM=" + upstream.URL}, "claude")
	x.setAgentEnv("AGENTBUS_FAKE_STEPS=" + string(raw))
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if imported {
		if err := os.WriteFile(filepath.Join(folder, "b.txt"), []byte("b0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	x.addRunner("far", folder)
	fs := x.folders()
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join(folder, p))
		if err != nil {
			return "<absent>"
		}
		return string(b)
	}
	apply := func(ws, turn string) *event.Applied {
		code, b := x.post("/api/v0/workspaces/"+ws+"/apply", map[string]any{"turn": turn})
		e := awaitAction(t, x.get, ws, code, b)
		if e.Applied == nil || e.Applied.Result != "applied" {
			t.Fatalf("apply of %s: %+v", turn, e.Applied)
		}
		sort.Strings(e.Applied.Files)
		return e.Applied
	}

	// t1 runs in a Copy workspace and is not applied.
	code, first := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref,
		"machine": fs[0].Machine, "prompt": "t1", "isolate": true})
	if code/100 != 2 || first.Turn == "" {
		t.Fatalf("POST /api/v0/turns t1: %d %+v", code, first)
	}
	waitForN(t, "t1 ended", 30*time.Second, func() bool { return x.turnState(first.Turn) == "finished" })
	_, b := x.get("/api/v0/sessions/" + first.Session)
	var sess struct {
		Session struct {
			Workspace string `json:"workspace"`
		} `json:"session"`
	}
	if json.Unmarshal(b, &sess) != nil || sess.Session.Workspace == "" {
		t.Fatalf("GET the session: %s", b)
	}
	ws := sess.Session.Workspace

	// The person edits b.txt before t2 asks for the folder: the update takes
	// that edit in.
	if imported {
		if err := os.WriteFile(filepath.Join(folder, "b.txt"), []byte("b1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// t2, a later turn of the same workspace, in a second session of it.
	code, sb := x.post("/api/v0/sessions", map[string]any{"workspace": ws})
	var second struct {
		Session string `json:"session"`
	}
	if code/100 != 2 || json.Unmarshal(sb, &second) != nil || second.Session == "" {
		t.Fatalf("POST /api/v0/sessions: %d %s", code, sb)
	}
	code, later := x.startTurnX(map[string]any{"session": second.Session, "agent": "claude", "prompt": "t2"})
	if code/100 != 2 || later.Turn == "" {
		t.Fatalf("POST /api/v0/turns t2: %d %+v", code, later)
	}
	waitForN(t, "t2 to reach its wait", 40*time.Second, func() bool { _, err := os.Stat(reached); return err == nil })

	// While t2 runs: the person applies t1, then puts a.txt back by hand.
	got := apply(ws, first.Turn)
	t.Logf("apply of t1 wrote %v; a.txt = %q", got.Files, read("a.txt"))
	if read("a.txt") != "ours\n" {
		t.Fatalf("the apply of t1 did not write a.txt: %q", read("a.txt"))
	}
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if imported {
		if err := os.WriteFile(filepath.Join(folder, "b.txt"), []byte("b0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(resume, []byte("go"), 0o600)
	waitForN(t, "t2 ended", 40*time.Second, func() bool { return x.turnState(later.Turn) == "finished" })

	code, cb := x.get("/api/v0/turns/" + later.Turn + "/changes")
	var changes struct {
		Changes []struct {
			Path string `json:"path"`
		} `json:"changes"`
	}
	json.Unmarshal(cb, &changes)
	var own []string
	for _, c := range changes.Changes {
		own = append(own, c.Path)
	}
	t.Logf("t2's changes (GET %d): %v", code, own)

	got = apply(ws, later.Turn)
	t.Logf("apply of t2 wrote %v; a.txt = %q", got.Files, read("a.txt"))
	if read("a.txt") != "0\n" {
		t.Errorf("after applying t2, a.txt = %q; want the person's %q", read("a.txt"), "0\n")
	}
	if imported && read("b.txt") != "b0\n" {
		t.Errorf("after applying t2, b.txt = %q; want the person's %q", read("b.txt"), "b0\n")
	}
	if strings.Join(got.Files, ",") != "d.txt" {
		t.Errorf("applying t2 wrote %v; want only t2's own [d.txt]", got.Files)
	}
}
