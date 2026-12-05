//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// #197, across processes: control, and a runner of its own holding the
// person's folder. A Copy workspace's copy goes missing after turn 1 was
// applied. Turn 2 ends failed and says why; no copy is made in its place,
// so no apply can undo turn 1's applied work. A turn not yet applied can
// still be applied, and once the workspace is closed its next turn starts
// from a fresh copy of the folder. Before, turn 2 made a new copy under the
// same id from the folder, and its apply removed new.txt while answering
// applied.
func TestXProcTurnWhoseCopyIsGoneFails(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	steps := map[string]any{
		"one":   []map[string]any{{"write": "new.txt=new\n"}},
		"keep":  []map[string]any{{"write": "kept.txt=kept\n"}},
		"two":   []map[string]any{{"write": "a.txt=edited by two\n"}},
		"three": []map[string]any{{"write": "three.txt=three\n"}},
	}
	raw, _ := json.Marshal(steps)
	x := startServerEnv(t, nil, "claude")
	x.setAgentEnv("AGENTBUS_FAKE_STEPS="+string(raw),
		`AGENTBUS_FAKE_STDOUT={"type":"result","session_id":"copy-gone","result":"done"}`)
	rn := x.startCopyRunner(t, "far", folder)
	f := x.folders()[0]

	code, one := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": f.Ref, "machine": f.Machine,
		"prompt": "one", "isolate": true})
	if code/100 != 2 || one.Turn == "" {
		t.Fatalf("turn one: %d %+v", code, one)
	}
	session := one.Session
	turn := func(prompt, want string) string {
		t.Helper()
		code, st := x.startTurnX(map[string]any{"session": session, "agent": "claude", "prompt": prompt})
		if code/100 != 2 || st.Turn == "" {
			t.Fatalf("turn %s: %d %+v", prompt, code, st)
		}
		waitForN(t, "turn "+prompt+" to end", 40*time.Second, func() bool {
			s := x.turnState(st.Turn)
			return s == "finished" || s == "failed"
		})
		if got := x.turnState(st.Turn); got != want {
			_, raw := x.get("/api/v0/turns/" + st.Turn)
			t.Fatalf("turn %s ended %s, want %s: %s", prompt, got, want, raw)
		}
		return st.Turn
	}
	waitForN(t, "turn one to end", 40*time.Second, func() bool { return x.turnState(one.Turn) == "finished" })
	_, sraw := x.get("/api/v0/sessions/" + session)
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
		t.Fatalf("session %s names no workspace: %s", session, sraw)
	}
	apply := func(turn string) *event.Applied {
		t.Helper()
		e := x.act(ws, "apply", map[string]any{"turn": turn})
		if e.Applied == nil || e.Applied.Result != "applied" {
			t.Fatalf("apply of %s: %+v", turn, e)
		}
		return e.Applied
	}
	apply(one.Turn)
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(folder, name))
		if err != nil {
			return "(absent)"
		}
		return string(b)
	}
	if got := read("new.txt"); got != "new\n" {
		t.Fatalf("new.txt after turn one's apply: %q", got)
	}
	keep := turn("keep", "finished")

	// The copy goes missing. The folder is moved away first: on Linux an
	// overlay copy may still be mounted in the runner's namespace, and a
	// mounted folder cannot be removed, but a folder above it can be moved.
	// What is left is removed when it can be.
	gone := rn.copies() + ".gone"
	if err := os.Rename(rn.copies(), gone); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(gone)

	two := turn("two", "failed")
	if _, raw := x.get("/api/v0/turns/" + two); !strings.Contains(string(raw), "copy is gone from its machine") {
		t.Fatalf("turn two's reason: %s", raw)
	}
	if entries, _ := os.ReadDir(rn.copies()); len(entries) != 0 {
		t.Fatalf("a copy was made in place of the missing one: %d entries in the copies folder", len(entries))
	}
	// An apply of turn two writes nothing: it has no changes.
	code, b := x.post("/api/v0/workspaces/"+ws+"/apply", map[string]any{"turn": two})
	if code == 202 {
		if e := awaitAction(t, x.get, ws, code, b); e.Applied != nil && len(e.Applied.Files) > 0 {
			t.Fatalf("an apply of turn two wrote %v", e.Applied.Files)
		}
	}
	if got := read("new.txt"); got != "new\n" {
		t.Fatalf("new.txt after turn two: %q, want turn one's applied work kept", got)
	}
	if got := read("a.txt"); got != "base\n" {
		t.Fatalf("a.txt after turn two: %q, want it unchanged", got)
	}

	// The turn not yet applied still applies, from control's record.
	if got := apply(keep); strings.Join(got.Files, ",") != "kept.txt" {
		t.Fatalf("the apply of the kept turn wrote %v, want only kept.txt", got.Files)
	}

	// Closed, the workspace's next turn starts from a fresh copy.
	if e := x.act(ws, "close", map[string]any{}); e.Kind != event.WorkspaceClosed {
		t.Fatalf("close: %+v", e)
	}
	three := turn("three", "finished")
	got := apply(three)
	sort.Strings(got.Files)
	if strings.Join(got.Files, ",") != "three.txt" {
		t.Fatalf("the apply of turn three wrote %v, want only three.txt", got.Files)
	}
	for name, want := range map[string]string{"a.txt": "base\n", "new.txt": "new\n", "kept.txt": "kept\n", "three.txt": "three\n"} {
		if got := read(name); got != want {
			t.Errorf("the folder's %s = %q, want %q", name, got, want)
		}
	}
}
