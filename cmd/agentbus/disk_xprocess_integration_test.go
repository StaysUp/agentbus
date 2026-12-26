//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The runner manages its own disk (0.7.1 item 14, slice 1), with control
// and a separate runner process each. The runner's free space is read from a
// file the test writes (AGENTBUS_TEST_DISK_FREE as a path), so no disk is
// filled; the runner reads it again on each walk, once a probe interval.

// plenty is a free space above every mark of any disk.
const plenty = 1_000_000_000_000

// diskRunner is a runner "far" of folders, started with control, whose free
// space the test sets with setFree.
type diskRunner struct {
	x       *xproc
	real    string // the runner's own folder, links resolved
	cmd     *exec.Cmd
	setFree func(int64)
}

// startDiskRunner starts control with a short probe interval and a runner of
// folders whose free space starts at plenty. env goes to the runner's
// agents too.
func startDiskRunner(t *testing.T, folders []string, env ...string) *diskRunner {
	t.Helper()
	x := startServerEnv(t, []string{"AGENTBUS_TEST_PROBE_MS=500"})
	file := filepath.Join(t.TempDir(), "free")
	setFree := func(n int64) {
		t.Helper()
		// Written whole and renamed, so the runner never reads half a number.
		tmp := file + ".tmp"
		if err := os.WriteFile(tmp, []byte(strconv.FormatInt(n, 10)), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, file); err != nil {
			t.Fatal(err)
		}
	}
	setFree(plenty)
	x.setAgentEnv(append([]string{"AGENTBUS_TEST_DISK_FREE=" + file, "ABTEST_FAKE_STDOUT=done", "CLAUDE_CONFIG_DIR=", "ABTEST_FAKE_HOME=1",
		"ABTEST_FAKE_WRITE=made.txt=made by the turn\n"}, env...)...)
	root := t.TempDir()
	t.Cleanup(func() { waitRunnerGoneAt(t, root) })
	cmd := x.startRunnerAt(x.base, "far", root, folders...)
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	return &diskRunner{x: x, real: real, cmd: cmd, setFree: setFree}
}

// copyPath is a path in the runner's copies folder.
func (d *diskRunner) copyPath(parts ...string) string {
	return filepath.Join(append([]string{d.real, "work", "copies"}, parts...)...)
}

// inCopy is the path that reaches name in the copy ws from the test.
func (d *diskRunner) inCopy(t *testing.T, ws, name string) string {
	t.Helper()
	return reachCopy(t, d.cmd, d.real, d.copyPath(ws, name))
}

// folderWith is a new folder holding a.txt.
func folderWith(t *testing.T) string {
	t.Helper()
	f := realTemp(t)
	if err := os.WriteFile(filepath.Join(f, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

// copyTurn runs a Copy turn in folder to its end, and answers its session
// and workspace.
func (d *diskRunner) copyTurn(t *testing.T, folder, prompt string) (session, ws string) {
	t.Helper()
	return d.copyTurnOf(t, "claude", folder, prompt)
}

// copyTurnOf is copyTurn with agent's turn.
func (d *diskRunner) copyTurnOf(t *testing.T, agent, folder, prompt string) (session, ws string) {
	t.Helper()
	code, st := d.x.startTurnX(map[string]any{"folder": folder, "agent": agent, "prompt": prompt, "mode": "copy"})
	if code/100 != 2 {
		t.Fatalf("the turn: %d %+v", code, st)
	}
	d.x.waitTurnEnd(st.Turn, "completed")
	return st.Session, workspaceOf(t, d.x, st.Session)
}

// plantBuild writes a build output in the cache of the copy ws, as a tool
// of its turn would: an empty cache folder takes no blocks on APFS.
func (d *diskRunner) plantBuild(t *testing.T, ws string) {
	t.Helper()
	p := d.copyPath(".caches", ws, "go-build", "ab", "out")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, 64<<10), 0o600); err != nil {
		t.Fatal(err)
	}
}

// tightFree is a free space under the tight mark and above the full one of
// the disk s reports.
func tightFree(t *testing.T, s *xStorage) int64 {
	t.Helper()
	if s.TightMark <= s.FullMark || s.FullMark <= 0 {
		t.Fatalf("marks: tight %d full %d, want tight above full above 0", s.TightMark, s.FullMark)
	}
	return (s.TightMark + s.FullMark) / 2
}

// Under the tight mark the runner clears a quiet copy's cache and temps:
// its changes stay in the copy, it still takes turns, and the next turn
// there runs and makes its cache again.
func TestXProcDiskTightClearsQuietCache(t *testing.T) {
	t.Parallel()
	folder := folderWith(t)
	d := startDiskRunner(t, []string{folder})
	session, ws := d.copyTurn(t, folder, "hi")
	// A build output in its cache, and a turn after it: the walk measures a
	// part again once a job that names it ended.
	d.plantBuild(t, ws)
	code, second := d.x.startTurnX(map[string]any{"session": session, "agent": "claude", "prompt": "build"})
	if code/100 != 2 {
		t.Fatalf("the second turn: %d %+v", code, second)
	}
	d.x.waitTurnEnd(second.Turn, "completed")
	ok := waitStorage(t, d.x, "far", "ok with the copy's cache", func(s *xStorage) bool {
		b, _ := s.kind("caches")
		return s.State == "ok" && b > 0
	})
	if _, err := os.Stat(d.copyPath(".caches", ws)); err != nil {
		t.Fatalf("the copy's cache before: %v", err)
	}

	d.setFree(tightFree(t, ok))
	tight := waitStorage(t, d.x, "far", "tight with the cache cleared", func(s *xStorage) bool {
		b, _ := s.kind("caches")
		return s.State == "tight" && b == 0 && s.freed("caches") > 0
	})
	if !tight.takes() || !tight.Low {
		t.Errorf("taking %v low %v, want turns taken under tight, and low", tight.Taking, tight.Low)
	}
	if tight.FreedBytes < tight.freed("caches") {
		t.Errorf("freed_bytes %d, less than the caches' %d", tight.FreedBytes, tight.freed("caches"))
	}
	if !strings.Contains(tight.Why, "tight mark") {
		t.Errorf("why %q, want it to name the tight mark", tight.Why)
	}
	if _, err := os.Lstat(d.copyPath(".caches", ws)); !os.IsNotExist(err) {
		t.Errorf("the quiet copy's cache: %v, want it cleared", err)
	}
	if b, err := os.ReadFile(d.inCopy(t, ws, "made.txt")); err != nil || string(b) != "made by the turn\n" {
		t.Errorf("the copy's change: %q %v, want it kept", b, err)
	}
	if b, err := os.ReadFile(d.inCopy(t, ws, "a.txt")); err != nil || string(b) != "one\n" {
		t.Errorf("the copy's own file: %q %v, want it kept", b, err)
	}

	// The next turn in the copy runs, and finds its changes there.
	code, again := d.x.startTurnX(map[string]any{"session": session, "agent": "claude", "prompt": "again"})
	if code/100 != 2 {
		t.Fatalf("the next turn: %d %+v", code, again)
	}
	d.x.waitTurnEnd(again.Turn, "completed")
	if _, err := os.Stat(d.inCopy(t, ws, "made.txt")); err != nil {
		t.Errorf("the copy's change after the next turn: %v", err)
	}
}

// Under the tight mark a copy whose turn runs keeps its cache, and the turn
// its temp folder, while a quiet copy's cache goes.
func TestXProcDiskTightKeepsRunningCache(t *testing.T) {
	t.Parallel()
	quietFolder, runFolder := folderWith(t), folderWith(t)
	release := filepath.Join(t.TempDir(), "release")
	d := startDiskRunner(t, []string{quietFolder, runFolder}, "ABTEST_FAKE_WAIT="+release, "ABTEST_FAKE_WAIT_PROMPT=hold")
	_, quiet := d.copyTurn(t, quietFolder, "hi")
	d.plantBuild(t, quiet)

	code, held := d.x.startTurnX(map[string]any{"folder": runFolder, "agent": "claude", "prompt": "hold", "mode": "copy"})
	if code/100 != 2 {
		t.Fatalf("the held turn: %d %+v", code, held)
	}
	waitFor(t, "the held turn running", func() bool { return d.x.turnState(held.Turn) == "working" })
	running := workspaceOf(t, d.x, held.Session)
	waitFor(t, "the running copy's cache", func() bool {
		_, err := os.Stat(d.copyPath(".caches", running))
		return err == nil
	})
	d.plantBuild(t, running)
	// The running turn's own temp folder, in the runner's folder of them
	// (engine.TurnTemps), outside the copies.
	turnTemps := d.x.turnTempsOf(d.real)
	var ownTemp string
	ents, _ := os.ReadDir(turnTemps)
	ents = slices.DeleteFunc(ents, func(e os.DirEntry) bool { return !e.IsDir() }) // its owner and turn files
	if len(ents) == 1 {
		ownTemp = filepath.Join(turnTemps, ents[0].Name())
	} else {
		t.Fatalf("the runner's folder of turns' temp folders %s holds %v, want the running turn's", turnTemps, ents)
	}
	ok := waitStorage(t, d.x, "far", "ok with two copies", func(s *xStorage) bool {
		_, n := s.kind("copies")
		return s.State == "ok" && n == 2
	})

	d.setFree(tightFree(t, ok))
	waitStorage(t, d.x, "far", "tight with a cache cleared", func(s *xStorage) bool {
		return s.State == "tight" && s.freed("caches") > 0
	})
	if _, err := os.Lstat(d.copyPath(".caches", quiet)); !os.IsNotExist(err) {
		t.Errorf("the quiet copy's cache: %v, want it cleared", err)
	}
	if _, err := os.Stat(d.copyPath(".caches", running)); err != nil {
		t.Errorf("the running copy's cache: %v, want it kept", err)
	}
	if _, err := os.Stat(ownTemp); err != nil {
		t.Errorf("the running turn's temp folder: %v, want it kept", err)
	}
	if st := d.x.turnState(held.Turn); st != "working" {
		t.Errorf("the held turn: %s, want it still running", st)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d.x.waitTurnEnd(held.Turn, "completed")
}

// Under the full mark the runner asks for no new turns: a turn waits,
// submitted, while an apply runs; once free space is back the turn runs.
func TestXProcDiskFullHoldsTurnsRunsApply(t *testing.T) {
	t.Parallel()
	folder := folderWith(t)
	d := startDiskRunner(t, []string{folder})
	session, ws := d.copyTurn(t, folder, "hi")
	waitStorage(t, d.x, "far", "ok, taking turns", func(s *xStorage) bool { return s.State == "ok" && s.takes() })

	d.setFree(1000)
	full := waitStorage(t, d.x, "far", "full, taking no turns", func(s *xStorage) bool {
		return s.State == "full" && s.Taking != nil && !*s.Taking
	})
	if !strings.Contains(full.Why, "full mark") || !strings.Contains(full.Why, "no new turns") {
		t.Errorf("why %q, want it to name the full mark and say no new turns", full.Why)
	}
	code, waiting := d.x.startTurnX(map[string]any{"session": session, "agent": "claude", "prompt": "again"})
	if code/100 != 2 {
		t.Fatalf("the turn under full: %d %+v", code, waiting)
	}

	if e := d.x.act(ws, "apply", map[string]any{}); e.Applied == nil || e.Applied.Result != "applied" {
		t.Fatalf("the apply under full: %+v", e)
	}
	if b, err := os.ReadFile(filepath.Join(folder, "made.txt")); err != nil || string(b) != "made by the turn\n" {
		t.Errorf("the applied change: %q %v", b, err)
	}
	if st := d.x.turnState(waiting.Turn); st != "submitted" {
		t.Errorf("the turn under full: %s, want it submitted, waiting for a runner", st)
	}

	d.setFree(plenty)
	waitStorage(t, d.x, "far", "ok, taking turns again", func(s *xStorage) bool { return s.State == "ok" && s.takes() })
	d.x.waitTurnEnd(waiting.Turn, "completed")
}

// The report names how the disk stands and why: the state, whether turns
// are taken, the marks worked out from the disk's size, and in words the
// free space and the mark it is under.
func TestXProcDiskReportNamesWhy(t *testing.T) {
	t.Parallel()
	d := startDiskRunner(t, []string{folderWith(t)})
	ok := waitStorage(t, d.x, "far", "ok", func(s *xStorage) bool { return s.State == "ok" })
	tight := min(ok.DiskTotal*15/100, 20_000_000_000)
	full := min(ok.DiskTotal*5/100, 5_000_000_000)
	if ok.TightMark != tight || ok.FullMark != full {
		t.Errorf("marks %d and %d, want %d and %d from the disk's %d bytes", ok.TightMark, ok.FullMark, tight, full, ok.DiskTotal)
	}
	if !ok.takes() || ok.Low || !strings.Contains(ok.Why, "above the tight mark") {
		t.Errorf("ok: taking %v low %v why %q outside %v", ok.Taking, ok.Low, ok.Why, ok.Outside)
	}
	for _, c := range []struct {
		free         int64
		state        string
		taking       bool
		says, amount string
	}{
		{tightFree(t, ok), "tight", true, "under the tight mark", gbOf(tightFree(t, ok))},
		{1000, "full", false, "under the full mark", "0.0 GB"},
	} {
		d.setFree(c.free)
		s := waitStorage(t, d.x, "far", c.state, func(s *xStorage) bool { return s.State == c.state })
		if s.takes() != c.taking || !s.Low || s.DiskFree != c.free {
			t.Errorf("%s: taking %v low %v free %d, want taking %v, low, free %d", c.state, s.Taking, s.Low, s.DiskFree, c.taking, c.free)
		}
		if s.Outside == nil || *s.Outside <= 0 {
			t.Errorf("%s: outside_bytes %v, want what else uses the disk", c.state, s.Outside)
		}
		if !strings.Contains(s.Why, c.says) || !strings.Contains(s.Why, c.amount+" free") {
			t.Errorf("%s: why %q, want %q and %q", c.state, s.Why, c.says, c.amount+" free")
		}
	}
}

// gbOf is n bytes as the runner says them in why.
func gbOf(n int64) string { return strconv.FormatFloat(float64(n)/1e9, 'f', 1, 64) + " GB" }

// A session's home stays after its workspace closes: the runner never
// removes one (disk step 1, his decision of 12-22). A home can hold a
// conversation the record cannot rebuild (agy keeps its own in .gemini; a
// vendor's resume state lives there), and a close is reversible. Two Copy
// turns of the fake agent on stand-in keys, so no sign-in on the machine is
// needed: as agy (in its session's own home, harness.Info.WallHome) and as
// claude on its key (in its session's own home on a runner that is not
// personal). After both workspaces close and their copies are gone, both
// homes are still there and still in the report, and the agy session's next
// turn runs in its home with its conversation as it was.
func TestXProcDiskHomeStaysAfterItsWorkspaceCloses(t *testing.T) {
	t.Parallel()
	folder := folderWith(t)
	d := startDiskRunner(t, []string{folder})
	for name, key := range map[string]string{"gemini": "AIzaFakeKeyForTheTest0123456789abcdef", "anthropic": "sk-ant-api03-FakeKeyForTheTest0123456789abcdef"} {
		d.x.setModelKey(name, key)
	}
	agentOf := func(name, harness string) string {
		code, raw := d.x.post("/api/v0/agents", map[string]any{"mode": "copy", "name": name, "harness": harness, "access": "api"})
		var agent struct{ ID string }
		if code != http.StatusCreated || json.Unmarshal(raw, &agent) != nil || agent.ID == "" {
			t.Fatalf("the %s agent: %d %s", harness, code, raw)
		}
		return agent.ID
	}
	agy, claude := agentOf("agy on its key", "agy"), agentOf("claude on its key", "claude")
	agySession, agyWS := d.copyTurnOf(t, agy, folder, "hi")
	claudeSession, claudeWS := d.copyTurnOf(t, claude, folder, "hi")
	homes := filepath.Join(d.real, "work", "homes", "sessions")
	agyHome, claudeHome := filepath.Join(homes, agySession), filepath.Join(homes, claudeSession)
	waitStorage(t, d.x, "far", "both open workspaces' homes in the report", func(s *xStorage) bool {
		_, n := s.kind("session_homes")
		return n == 2
	})
	conv := filepath.Join(agyHome, ".gemini", "conversations", "c1.json")
	if err := os.MkdirAll(filepath.Dir(conv), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conv, []byte(`{"turns":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, ws := range []string{agyWS, claudeWS} {
		if code, raw := d.x.post("/api/v0/workspaces/"+ws+"/close", nil); code/100 != 2 {
			t.Fatalf("close: %d %s", code, raw)
		}
	}
	// The closes have run once the report counts no copy: the walk that
	// follows them counts the homes too.
	waitStorage(t, d.x, "far", "both copies gone, both homes kept", func(s *xStorage) bool {
		_, copies := s.kind("copies")
		_, n := s.kind("session_homes")
		return copies == 0 && n == 2
	})
	for _, h := range []string{agyHome, claudeHome} {
		if _, err := os.Stat(h); err != nil {
			t.Fatalf("a session's home after its workspace closed: %v, want it kept", err)
		}
	}
	// The agy session's next turn opens its workspace again, in the same
	// home: the file each turn leaves there is made again.
	left := filepath.Join(agyHome, "left-by-a-turn")
	if err := os.Remove(left); err != nil {
		t.Fatal(err)
	}
	code, raw := d.x.post("/api/v0/turns", map[string]any{"session": agySession, "agent": agy, "prompt": "again"})
	var st turnStart
	if code/100 != 2 || json.Unmarshal(raw, &st) != nil || st.Turn == "" {
		t.Fatalf("the agy session's next turn: %d %s", code, raw)
	}
	d.x.waitTurnEnd(st.Turn, "completed")
	if b, err := os.ReadFile(conv); err != nil || string(b) != `{"turns":1}` {
		t.Errorf("agy's conversation after its next turn: %q %v, want it as it was", b, err)
	}
	if _, err := os.Stat(left); err != nil {
		t.Errorf("the next turn did not run in the session's home: %v", err)
	}
}
