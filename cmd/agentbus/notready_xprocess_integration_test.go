//go:build integration

package main

// A Copy workspace across real processes: control, and a runner of its own
// holding the person's folder. While a turn of the workspace runs, and the
// record holds nothing left to apply, the workspace's changes are not ready:
// the preview answers 409 and so does an apply of the whole workspace, never
// an empty preview or "already applied" (#457: the cockpit read the preview
// before the turn's job ended, got nothing, and left out the "N files
// changed, not applied" line). Once the turn ends, the preview has its
// files. Both the first turn (no copy recorded yet) and a later one (after
// everything was applied) are checked.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChangesNotReadyWhileATurnRuns(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	reached1, resume1 := filepath.Join(dir, "reached1"), filepath.Join(dir, "resume1")
	reached2, resume2 := filepath.Join(dir, "reached2"), filepath.Join(dir, "resume2")
	steps := map[string]any{
		"t1": []map[string]any{{"write": "a.txt=ours\n"}, {"files": reached1}, {"wait": resume1}},
		"t2": []map[string]any{{"write": "b.txt=two\n"}, {"files": reached2}, {"wait": resume2}},
	}
	raw, _ := json.Marshal(steps)
	x := startServerEnv(t, nil, "claude")
	x.setAgentEnv("ABTEST_FAKE_STEPS=" + string(raw))
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	x.addRunner("far", folder)
	fs := x.folders()

	type page struct {
		Unapplied bool `json:"unapplied"`
		Files     []struct {
			Path string `json:"path"`
		} `json:"files"`
	}
	notReady := func(when, ws string) {
		t.Helper()
		code, b := x.get("/api/v0/workspaces/" + ws + "/changes")
		if code != 409 || !strings.Contains(string(b), "not ready") {
			t.Fatalf("changes %s: %d %s, want 409 not ready", when, code, b)
		}
		code, b = x.post("/api/v0/workspaces/"+ws+"/apply", map[string]any{})
		if code != 409 || !strings.Contains(string(b), "not ready") {
			t.Fatalf("apply %s: %d %s, want 409 not ready", when, code, b)
		}
	}
	// ready waits for the turn's job to end (the preview stops answering
	// 409), and answers the first preview after it.
	ready := func(when, ws, file string) {
		t.Helper()
		var code int
		var b []byte
		waitFor(t, "the turn to end "+when, func() bool {
			code, b = x.get("/api/v0/workspaces/" + ws + "/changes")
			return code != 409
		})
		var p page
		if code != 200 || json.Unmarshal(b, &p) != nil || !p.Unapplied || len(p.Files) != 1 || p.Files[0].Path != file {
			t.Fatalf("changes %s: %d %s, want %s unapplied", when, code, b, file)
		}
	}
	reachedFile := func(p string) func() bool {
		return func() bool { _, err := os.Stat(p); return err == nil }
	}

	// The first turn, in a copy: not ready while it runs.
	code, first := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref,
		"machine": fs[0].Machine, "prompt": "t1", "isolate": true})
	if code/100 != 2 || first.Turn == "" {
		t.Fatalf("POST /api/v0/turns t1: %d %+v", code, first)
	}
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
	waitFor(t, "t1 to reach its wait", reachedFile(reached1))
	notReady("while the first turn runs", ws)
	os.WriteFile(resume1, nil, 0o600)
	ready("after the first turn", ws, "a.txt")

	// Apply it: nothing in the record is left to apply.
	code, b = x.post("/api/v0/workspaces/"+ws+"/apply", map[string]any{})
	if e := awaitAction(t, x.get, ws, code, b); e.Applied == nil || e.Applied.Result != "applied" {
		t.Fatalf("apply t1: %+v", e.Applied)
	}

	// A later turn: not ready while it runs.
	// In a second session of the workspace, so the fake agent gets the
	// prompt as it is, with no history before it.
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
	waitFor(t, "t2 to reach its wait", reachedFile(reached2))
	notReady("while a later turn runs", ws)
	os.WriteFile(resume2, nil, 0o600)
	ready("after the later turn", ws, "b.txt")
}
