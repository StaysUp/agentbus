//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

// #438, across processes: control, and a runner of its own holding the
// person's folder. An apply that cannot write says why and whether it wrote
// any file, in the record and in GET /api/v0/turns/{id}/diff. A subfolder
// the runner cannot write stops the first apply before any file is in place:
// wrote none (before, it answered that the changes "could not all be
// written" with an empty file list). The second writes a.txt and stops at
// sub/b.txt: wrote some, a.txt listed.
func TestXProcApplySaysWhyAndWhatItWrote(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root writes a read-only folder")
	}
	folder := t.TempDir()
	sub := filepath.Join(folder, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "keep.txt"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(sub, 0o755) })
	steps := map[string]any{
		"one": []map[string]any{{"write": "sub/x.txt=x\n"}},
		"two": []map[string]any{{"write": "a.txt=A\n;sub/b.txt=B\n"}},
	}
	raw, _ := json.Marshal(steps)
	x := startServerEnv(t, nil, "claude")
	x.setAgentEnv("ABTEST_FAKE_STEPS="+string(raw),
		`ABTEST_FAKE_STDOUT={"type":"result","session_id":"apply-reason","result":"done"}`)
	x.startCopyRunner(t, "far", folder)
	f := x.folders()[0]

	code, one := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": f.Ref, "machine": f.Machine,
		"prompt": "one", "isolate": true})
	if code/100 != 2 || one.Turn == "" {
		t.Fatalf("turn one: %d %+v", code, one)
	}
	waitFor(t, "turn one to end", func() bool { return x.turnState(one.Turn) == "completed" })
	_, sraw := x.get("/api/v0/sessions/" + one.Session)
	var s struct {
		Session struct {
			Workspace string `json:"workspace"`
		} `json:"session"`
		Workspace string `json:"workspace"`
	}
	json.Unmarshal(sraw, &s)
	ws := s.Workspace
	if ws == "" {
		ws = s.Session.Workspace
	}
	if ws == "" {
		t.Fatalf("session %s names no workspace: %s", one.Session, sraw)
	}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(folder, name))
		return err == nil
	}
	diffApply := func(turn string) event.Applied {
		t.Helper()
		_, raw := x.get("/api/v0/turns/" + turn + "/diff")
		var d struct {
			Apply struct {
				State     string   `json:"state"`
				Files     []string `json:"files"`
				Error     string   `json:"error"`
				Reason    string   `json:"reason"`
				Wrote     string   `json:"wrote"`
				StoppedAt string   `json:"stopped_at"`
			} `json:"apply"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatalf("diff of %s: %s", turn, raw)
		}
		a := d.Apply
		return event.Applied{Result: a.State, Files: a.Files, Error: a.Error, Reason: a.Reason, Wrote: a.Wrote, StoppedAt: a.StoppedAt}
	}

	// Nothing written: the first file's own folder refuses it.
	if err := os.Chmod(sub, 0o555); err != nil {
		t.Fatal(err)
	}
	e := x.act(ws, "apply", map[string]any{"turn": one.Turn})
	a := e.Applied
	if a == nil || a.Result != "refused" || a.Reason != "not_writable" || a.Wrote != "none" ||
		a.StoppedAt != "sub/x.txt" || len(a.Files) != 0 || !strings.Contains(a.Error, "no file was written") {
		t.Fatalf("apply into a read-only sub: %+v", a)
	}
	if got := diffApply(one.Turn); got.Result != "refused" || got.Reason != "not_writable" || got.Wrote != "none" || got.StoppedAt != "sub/x.txt" {
		t.Fatalf("the diff's apply: %+v", got)
	}
	if exists("sub/x.txt") {
		t.Fatal("sub/x.txt was written")
	}
	// Once the folder can be written, the same changes apply.
	os.Chmod(sub, 0o755)
	if e := x.act(ws, "apply", map[string]any{"turn": one.Turn}); e.Applied == nil || e.Applied.Result != "applied" ||
		e.Applied.Reason != "" || e.Applied.Wrote != "" || !exists("sub/x.txt") {
		t.Fatalf("apply once sub can be written: %+v", e.Applied)
	}

	// Some written: a.txt goes in first, then sub/b.txt is refused.
	code, two := x.startTurnX(map[string]any{"session": one.Session, "agent": "claude", "prompt": "two"})
	if code/100 != 2 || two.Turn == "" {
		t.Fatalf("turn two: %d %+v", code, two)
	}
	waitFor(t, "turn two to end", func() bool { return x.turnState(two.Turn) == "completed" })
	if err := os.Chmod(sub, 0o555); err != nil {
		t.Fatal(err)
	}
	a = x.act(ws, "apply", map[string]any{"turn": two.Turn}).Applied
	if a == nil || a.Result != "refused" || a.Reason != "not_writable" || a.Wrote != "some" ||
		a.StoppedAt != "sub/b.txt" || !slices.Equal(a.Files, []string{"a.txt"}) {
		t.Fatalf("apply part way: %+v", a)
	}
	if got := diffApply(two.Turn); got.Reason != "not_writable" || got.Wrote != "some" || got.StoppedAt != "sub/b.txt" {
		t.Fatalf("the diff's apply part way: %+v", got)
	}
	if !exists("a.txt") || exists("sub/b.txt") {
		t.Fatalf("after the partial apply: a.txt %v, sub/b.txt %v", exists("a.txt"), exists("sub/b.txt"))
	}
}
