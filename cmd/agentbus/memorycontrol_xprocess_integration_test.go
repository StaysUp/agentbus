//go:build integration

package main

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/packages/packagestest"
)

// An agent's memory files are control's at every turn's start, on each
// machine: control and two runner processes. An edit by PUT reaches the next
// turn on both. A file changed in one home is put back there, and the changed
// one is kept and named in the run's record. A home that is gone is built
// again the same. A file taken out on control leaves both homes.
func TestXProcMemoryFilesAreControlsOnEachMachine(t *testing.T) {
	t.Parallel()
	x := startServer(t)
	x.setAgentEnv("ABTEST_FAKE_STDOUT=done")
	machines, folders := []string{"one", "two"}, map[string]xFolder{}
	for i, m := range machines {
		x.addRunner(m, realTemp(t))
		x.waitFolders(i + 1)
		for _, f := range x.folders() {
			if !slices.Contains(slices.Collect(maps.Values(folders)), f) {
				folders[m] = f
			}
		}
	}

	fields := func(memory map[string]string) map[string]any {
		return map[string]any{"name": "Builder", "harness": "claude", "access": "subscription", "memory": memory}
	}
	memory := map[string]string{"CLAUDE.md": "rules v1\n", "memory/notes.md": "notes v1\n"}
	body := fields(memory)
	body["mode"], body["home"] = "direct", "agent"
	code, raw := x.post("/api/v0/agents", packagestest.Fields(body))
	var made struct{ ID string }
	if code != 201 || json.Unmarshal(raw, &made) != nil || made.ID == "" {
		t.Fatalf("saving the agent: %d %s", code, raw)
	}
	agent := made.ID
	put := func(memory map[string]string) {
		t.Helper()
		if code, raw := x.do("PUT", "/api/v0/agents/"+agent, fields(memory)); code != 200 {
			t.Fatalf("PUT: %d %s", code, raw)
		}
	}
	home := func(machine string) string {
		return filepath.Join(x.runnerHomes[machine], "work", "homes", "agents", agent)
	}
	// turn runs one turn on machine. Its home then holds control's files and no
	// other, and its record names those written, and the texts kept.
	turn := func(machine string, memory map[string]string, written []string, kept map[string]string) {
		t.Helper()
		code, st := x.startTurnX(map[string]any{"folder_ref": folders[machine].Ref, "machine": folders[machine].Machine, "agent": agent, "prompt": "work"})
		if code/100 != 2 {
			t.Fatalf("the turn on %s: %d %+v", machine, code, st)
		}
		x.waitTurnEnd(st.Turn, "completed")
		var run event.Event
		for _, ev := range x.sessionEvents(st.Session) {
			if ev.Kind == event.RunStarted {
				run = ev
			}
		}
		if !slices.Equal(run.HomeWritten, written) || len(run.HomeKept) != len(kept) {
			t.Errorf("on %s the record says written %q, kept %q, want %q and %v", machine, run.HomeWritten, run.HomeKept, written, kept)
		}
		for _, at := range run.HomeKept {
			_, name, _ := strings.Cut(strings.TrimPrefix(at, "memory-kept/"), "/")
			if b, err := os.ReadFile(filepath.Join(home(machine), at)); err != nil || kept[name] != string(b) || len(b) == 0 {
				t.Errorf("on %s %s holds %q, %v, want one of %q", machine, at, b, err, kept)
			}
		}
		if got := mdFiles(t, filepath.Join(home(machine), ".claude")); !maps.Equal(got, memory) {
			t.Errorf("on %s the home holds %q, want %q", machine, got, memory)
		}
	}
	both := []string{"CLAUDE.md", "memory/notes.md"}
	for _, m := range machines {
		turn(m, memory, both, nil)
	}

	// An edit on control.
	memory["CLAUDE.md"] = "rules v2\n"
	put(memory)
	for _, m := range machines {
		turn(m, memory, []string{"CLAUDE.md"}, nil)
	}

	// A change in one home, as a tool saves a file: renamed over it.
	at := filepath.Join(home("one"), ".claude", "CLAUDE.md")
	if err := os.WriteFile(at+".tmp", []byte("the agent's own\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(at+".tmp", at); err != nil {
		t.Fatal(err)
	}
	turn("one", memory, []string{"CLAUDE.md"}, map[string]string{".claude/CLAUDE.md": "the agent's own\n"})
	turn("two", memory, nil, nil)

	// A home that is gone.
	if err := os.RemoveAll(home("two")); err != nil {
		t.Fatal(err)
	}
	turn("two", memory, both, nil)

	// A file control no longer has.
	delete(memory, "memory/notes.md")
	put(memory)
	for _, m := range machines {
		turn(m, memory, nil, nil)
	}
}

// mdFiles are the .md files below dir, path to text.
func mdFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		got[filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}
