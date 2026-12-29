package run

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// standIn makes procTable read *table for the rest of the test.
func standIn(t *testing.T, table *[]proc) {
	t.Helper()
	old := procTable
	procTable = func(int64) ([]proc, error) { return *table, nil }
	t.Cleanup(func() { procTable = old })
}

func readSaved(t *testing.T, path string) savedFile {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f savedFile
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func writeSaved(t *testing.T, dir, name string, f savedFile) string {
	t.Helper()
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A tree is saved when it starts, again when a reading adds a member, and
// not when a member only exits. Loaded again, it matches by pid and start.
func TestTreeFileSaveAndLoad(t *testing.T) {
	dir := t.TempDir()
	table := []proc{{pid: 100, ppid: 90, sid: 100, start: 50}}
	standIn(t, &table)
	tr := &procTree{root: 100, rootStart: 50, members: map[int]int64{}, read: procTable, stop: make(chan struct{}),
		file: newTreeFile(dir, "t_1", "ws_1", 100, 50)}
	tr.save()
	path := filepath.Join(dir, "t_1.100.50.json")
	if f := readSaved(t, path); f.Turn != "t_1" || f.Workspace != "ws_1" || f.Root != (savedProc{100, 50}) || len(f.Members) != 0 || f.Boot != bootID() {
		t.Fatalf("saved at start: %+v", f)
	}
	table = append(table, proc{pid: 101, ppid: 100, sid: 100, start: 51})
	tr.refresh()
	if f := readSaved(t, path); len(f.Members) != 1 || f.Members[0] != (savedProc{101, 51}) {
		t.Fatalf("saved on a join: %+v", f)
	}
	// An exit writes nothing: the file is left as it was.
	if err := os.WriteFile(path, []byte("marker"), 0o600); err != nil {
		t.Fatal(err)
	}
	table = table[:1]
	tr.refresh()
	if b, _ := os.ReadFile(path); string(b) != "marker" {
		t.Fatalf("an exit rewrote the file: %q", b)
	}
	if newTreeFile(dir, "../t", "", 1, 1) != nil || newTreeFile("", "t_1", "", 1, 1) != nil {
		t.Fatal("a tree file for a bad turn id or no folder")
	}
}

// The load's rules: a reused pid is not a member; the parent chain widens to
// a fixed point; the session counts only while the saved root runs; a file
// with no member running, from another boot, or unreadable is removed; a
// turn skip names is left alone.
func TestLoadTrees(t *testing.T) {
	dir := t.TempDir()
	boot := bootID()
	// t_a: its root 100 is gone; member 101 runs, 102 is a reused pid.
	writeSaved(t, dir, "t_a.100.json", savedFile{V: 1, Turn: "t_a", Boot: boot, Root: savedProc{100, 50},
		Members: []savedProc{{101, 51}, {102, 52}}})
	// t_b: its root 200 runs, with a session member 203 the file never named.
	writeSaved(t, dir, "t_b.200.json", savedFile{V: 1, Turn: "t_b", Workspace: "ws_b", Boot: boot, Root: savedProc{200, 60}})
	gone := writeSaved(t, dir, "t_c.300.json", savedFile{V: 1, Turn: "t_c", Boot: boot, Root: savedProc{300, 70}})
	otherBoot := writeSaved(t, dir, "t_d.400.json", savedFile{V: 1, Turn: "t_d", Boot: boot + "-other", Root: savedProc{400, 80}})
	skipped := writeSaved(t, dir, "t_e.500.json", savedFile{V: 1, Turn: "t_e", Boot: boot, Root: savedProc{500, 90}})
	bad := filepath.Join(dir, "t_f.600.json")
	if err := os.WriteFile(bad, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	table := []proc{
		{pid: 1, sid: 1},
		{pid: 101, ppid: 1, sid: 100, start: 51},
		{pid: 102, ppid: 1, sid: 100, start: 99},   // same pid, another start
		{pid: 103, ppid: 101, sid: 103, start: 55}, // under a member: the chain
		{pid: 104, ppid: 103, sid: 104, start: 56}, // and under that
		{pid: 105, ppid: 1, sid: 100, start: 57},   // the gone root's session: not counted
		{pid: 200, ppid: 1, sid: 200, start: 60},
		{pid: 203, ppid: 1, sid: 200, start: 61}, // the running root's session
		{pid: 204, ppid: 1, sid: 200, start: 59}, // older than the root
		{pid: 500, ppid: 1, sid: 500, start: 90},
	}
	standIn(t, &table)
	var unreadable []any
	got, _ := loadTrees(dir, func(turn string) bool { return turn == "t_e" }, func(_ string, a ...any) { unreadable = append(unreadable, a...) })
	by := map[string]*SavedTree{}
	for _, s := range got {
		by[s.Turn] = s
	}
	if len(got) != 2 || by["t_a"] == nil || by["t_b"] == nil {
		t.Fatalf("loaded %d trees: %v", len(got), by)
	}
	if m := members(by["t_a"].tree); !same(m, []int{101, 103, 104}) || !by["t_a"].widened {
		t.Fatalf("t_a members %v widened %v, want 101 103 104 true", m, by["t_a"].widened)
	}
	if m := members(by["t_b"].tree); !same(m, []int{200, 203}) || by["t_b"].Workspace != "ws_b" {
		t.Fatalf("t_b members %v, want 200 203", m)
	}
	for _, p := range []string{gone, otherBoot, bad} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s was not removed", filepath.Base(p))
		}
	}
	if _, err := os.Stat(skipped); err != nil {
		t.Errorf("a skipped turn's file: %v", err)
	}
	if len(unreadable) != 1 || unreadable[0] != "t_f.600.json" {
		t.Errorf("logged unreadable %v", unreadable)
	}
	// Kept and widened, it is saved again with what the load found.
	by["t_a"].Keep()
	if f := readSaved(t, filepath.Join(dir, "t_a.100.json")); len(f.Members) != 3 || f.Root != (savedProc{100, 50}) {
		t.Fatalf("saved again: %+v", f)
	}
	// Nothing of it runs any more: its end removes the file.
	table = table[:1]
	by["t_a"].End(0)
	if _, err := os.Stat(filepath.Join(dir, "t_a.100.json")); !os.IsNotExist(err) {
		t.Fatal("an ended tree with nothing left kept its file")
	}
}

// A loaded tree whose table cannot be read again signals nothing: no member's
// pid is checked against its start time any more (Codex review, 12-19). Its
// file stays for a later sweep.
func TestLoadedTreeUnreadableSignalsNothing(t *testing.T) {
	dir := t.TempDir()
	p := writeSaved(t, dir, "t_a.100.50.json", savedFile{V: 1, Turn: "t_a", Boot: bootID(), Root: savedProc{100, 50},
		Members: []savedProc{{101, 51}}})
	table := []proc{{pid: 1, sid: 1}, {pid: 101, ppid: 1, sid: 100, start: 51}}
	standIn(t, &table)
	saved, _ := loadTrees(dir, nil, t.Logf)
	if len(saved) != 1 {
		t.Fatalf("loaded %d", len(saved))
	}
	fail := true
	saved[0].tree.read = func(int64) ([]proc, error) {
		if fail {
			return nil, errors.New("unreadable")
		}
		return table, nil
	}
	if saved[0].tree.left() != 0 {
		t.Fatal("an unreadable table left members to signal")
	}
	saved[0].tree.forget()
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("an unreadable table removed the file: %v", err)
	}
	// The table reads again: the member, kept, is found and still counts,
	// so its file stays (Codex re-look, 12-19).
	fail = false
	saved[0].tree.forget()
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("a read that recovered removed the file of a running member: %v", err)
	}
	if saved[0].tree.left() != 1 {
		t.Fatal("the member was lost across the failed read")
	}
}

// A file with no boot named, or a system whose boot cannot be read, never
// matches: an empty boot equals an empty boot (Codex review, 12-19).
func TestTreeFileNeedsABoot(t *testing.T) {
	dir := t.TempDir()
	p := writeSaved(t, dir, "t_a.100.50.json", savedFile{V: 1, Turn: "t_a", Root: savedProc{100, 50}})
	table := []proc{{pid: 100, ppid: 1, sid: 100, start: 50}}
	standIn(t, &table)
	if got, _ := loadTrees(dir, nil, t.Logf); len(got) != 0 {
		t.Fatalf("a file with no boot loaded %d trees", len(got))
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("a file with no boot was kept")
	}
}
