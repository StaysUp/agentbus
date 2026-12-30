//go:build integration

package main

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/proctag"
	engine "github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/testwait"
)

// fakeSocketName is the socket the fake agent binds in its TMPDIR
// (ABTEST_FAKE_BIND): 40 bytes, as long as the long names tools use
// (tmux-501/default is 16, an ssh-agent's folder and agent.<pid> about 27).
const fakeSocketName = "agentbus-test-socket-0123456789abcdef.sk"

// turnTempsOf is the folder of walled turns' temp folders of the runner
// whose folder is root, as the runner works it out from its own
// environment: its root (engine.TurnTempRootOfTestBuild) and its data
// folder. Every test that names a runner's temp folder asks this.
func (x *xproc) turnTempsOf(root string) string {
	env := append(ownEnv(x.t).Environ(), x.agentEnv...)
	getenv := func(k string) string {
		v := ""
		for _, kv := range env {
			if n, val, ok := strings.Cut(kv, "="); ok && n == k {
				v = val
			}
		}
		return v
	}
	// The test build's root (engine.TurnTempRootOfTestBuild), the one the
	// runner's process works out from this environment, and the runner's
	// folder in it as the runner picks it (engine.TurnTempsFor).
	tempRoot := engine.TurnTempRootOfTestBuild(getenv)
	if tempRoot == "" {
		x.t.Fatal("the runner's environment gives no root of turns' temp folders (ownEnv)")
	}
	return engine.TurnTempsFor(tempRoot, stateOf(root))
}

// A runner removes what a crash left in its own folder of turns' temp
// folders as it starts, and keeps another runner's beside it, with control
// and the runner in separate processes. A walled turn's TMPDIR is then a new
// folder in it, short enough that the agent binds a Unix socket there, and
// the folder is gone once the turn ends.
func TestXProcTurnTempsOfARunner(t *testing.T) {
	t.Parallel()
	x := startServer(t)
	x.setAgentEnv("ABTEST_FAKE_BIND=1", "ABTEST_FAKE_STDOUT=done", "CLAUDE_CONFIG_DIR=", "ABTEST_FAKE_HOME=1")
	root := t.TempDir()
	mine := x.turnTempsOf(root)
	otherRoot := t.TempDir()
	other := x.turnTempsOf(otherRoot)
	if mine == other || filepath.Dir(mine) != filepath.Dir(other) {
		t.Fatalf("two runners' folders %s and %s, want two in one root", mine, other)
	}
	t.Cleanup(func() { os.RemoveAll(other) })
	// Each folder as its runner makes it, with its owner file: what a crash
	// of each left.
	for _, at := range []struct{ dir, data string }{{mine, root}, {other, otherRoot}} {
		if got, err := engine.PickTurnTemps(filepath.Dir(mine), stateOf(at.data)); err != nil || got != at.dir {
			t.Fatalf("the runner's folder: %s %v, want %s", got, err, at.dir)
		}
	}
	for _, p := range []string{filepath.Join(mine, "0badc0de", "f"), filepath.Join(other, "0badc0de", "f")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("left by a crash"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	folder := folderWith(t)
	t.Cleanup(func() { waitRunnerGoneAt(t, root) })
	x.startRunnerAt(x.base, "far", root, folder)
	if _, err := os.Lstat(filepath.Join(mine, "0badc0de")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("what a crash left in the runner's own folder is there after its start: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(other, "0badc0de", "f")); err != nil || string(b) != "left by a crash" {
		t.Errorf("another runner's turn's temp folder: %q %v, want it kept", b, err)
	}

	waitWallReport(t, x, "far")
	code, st := x.startTurnX(map[string]any{"folder": folder, "agent": "claude", "prompt": "bind", "mode": "direct"})
	if code/100 != 2 {
		t.Fatalf("the turn: %d %+v", code, st)
	}
	x.waitTurnEnd(st.Turn, "completed")
	// A runner inside a turn whose TMPDIR an older build made long has no
	// short root to give (engine.TurnTempRoot): the bind is not checked
	// there.
	if real, err := filepath.EvalSymlinks(filepath.Dir(mine)); err == nil && len(real)+1+8+1+8+1+len(fakeSocketName) <= 103 {
		if b, err := os.ReadFile(filepath.Join(folder, "bound.txt")); err != nil || string(b) != "ok" {
			t.Errorf("the walled turn could not bind a socket in its TMPDIR, in %s", mine)
		}
	} else {
		t.Logf("not checked: the bind, in a root %s too long for a socket (a runner inside an older build's turn)", filepath.Dir(mine))
	}
	if left, _ := os.ReadDir(mine); len(left) != 1 || left[0].Name() != ".owner" {
		t.Errorf("the runner's folder of turns' temp folders holds %v after its turn ended, want its owner file only", left)
	}
}

// Every turn has a temp folder of its own with no box too (#944), with
// control and the runner in separate processes: an agent in a folder, one
// with no folder and a command line, all at once, each find TMPDIR set to a
// folder of their own, short enough for a socket, and each is gone once its
// turn ends.
func TestXProcEveryTurnHasItsOwnTemp(t *testing.T) {
	t.Parallel()
	// A root as short as the machine's real one, where /tmp can be written.
	short := false
	for {
		root := filepath.Join("/tmp", "t"+rand.Text()[:5])
		err := os.Mkdir(root, 0o700)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if short = err == nil; short {
			t.Cleanup(func() { os.RemoveAll(root) })
			ownEnv(t).Setenv(engine.TurnTempRootVar, root)
		}
		break
	}
	x := startServerEnv(t, nil, "claude")
	said, release := t.TempDir(), filepath.Join(t.TempDir(), "release")
	// Each agent's report goes in the folder it works in.
	x.setAgentEnv("ABTEST_FAKE_BIND=1", "ABTEST_FAKE_OUT=report.json", "ABTEST_FAKE_WAIT="+release)
	folder := realTemp(t)
	x.addRunner("far", folder)
	mine := x.turnTempsOf(x.runnerHomes["far"])

	agent := boxAgent(t, x, "Open", "none")
	session, _ := sessionIn(t, x, x.folders()[0])
	inFolder := startAs(t, x, x.tok, session, agent, "hi")
	start := func(body map[string]any) turnStart {
		t.Helper()
		code, st := x.startTurnX(body)
		if code/100 != 2 || st.Turn == "" {
			t.Fatalf("the turn %v: %d %+v", body, code, st)
		}
		return st
	}
	turns := map[string]turnStart{
		"an agent in a folder": inFolder,
		"an agent, no folder":  start(map[string]any{"agent": agent, "prompt": "hi"}),
		"a command, no folder": start(map[string]any{"command": `echo "$TMPDIR" > "` + said + `/cmd.tmp"; mv "` + said + `/cmd.tmp" "` + said + `/cmd"; until [ -e "` + release + `" ]; do sleep 0.05; done`}),
	}
	seen := map[string]string{}
	for what, turn := range turns {
		tmp := ""
		if what == "a command, no folder" {
			testwait.ForFile(filepath.Join(said, "cmd"))
			b, _ := os.ReadFile(filepath.Join(said, "cmd"))
			tmp = strings.TrimSpace(string(b))
		} else {
			at := folder
			if what == "an agent, no folder" {
				at = filepath.Join(scratchIn(workOf(x.runnerHomes["far"])), turn.Session)
			}
			for _, kv := range readReport(t, filepath.Join(at, "report.json")).Env {
				if v, ok := strings.CutPrefix(kv, "TMPDIR="); ok {
					tmp = v
				}
			}
		}
		if filepath.Dir(filepath.Clean(tmp)) != mine || !strings.HasSuffix(tmp, "/") {
			t.Errorf("%s: TMPDIR is %q, want a folder of its own in %s", what, tmp, mine)
			continue
		}
		if fi, err := os.Lstat(filepath.Clean(tmp)); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
			t.Errorf("%s: its TMPDIR %s while it runs: %v %v, want a folder of 0700", what, tmp, fi, err)
		}
		if other := seen[tmp]; other != "" {
			t.Errorf("%s and %s have one TMPDIR %s at once", what, other, tmp)
		}
		seen[tmp] = what
		if short && len(tmp) > engine.TurnTempMax {
			t.Errorf("%s: its TMPDIR %s is %d bytes, want at most %d", what, tmp, len(tmp), engine.TurnTempMax)
		}
	}
	if short {
		if b, err := os.ReadFile(filepath.Join(folder, "bound.txt")); err != nil || string(b) != "ok" {
			t.Errorf("the agent could not bind a socket in its TMPDIR: %q %v", b, err)
		}
	} else {
		t.Log("not checked: the length and the bind, as /tmp is not writable here (a boxed turn's wall)")
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, turn := range turns {
		x.waitTurnEnd(turn.Turn, "completed")
	}
	// The folder goes just after the turn's end is on the record.
	waitFor(t, "the turns' temp folders to go", func() bool {
		left, err := os.ReadDir(mine)
		return err == nil && len(left) == 1 && left[0].Name() == ".owner"
	})
}

// A runner stopped hard while a turn with no box runs leaves the turn's temp
// folder; the runner clears it when it starts again, once no process of the
// turn runs.
func TestXProcAnUnboxedTurnsTempGoesAfterACutOff(t *testing.T) {
	t.Parallel()
	x := startServerEnv(t, nil, "claude")
	release := filepath.Join(t.TempDir(), "release")
	x.setAgentEnv("ABTEST_FAKE_OUT=report.json", "ABTEST_FAKE_WAIT="+release)
	home, folder := t.TempDir(), realTemp(t)
	signInRunner(t, x.base, x.tok, home, "far")
	rn := x.startSweepRunner(t, home, folder)
	x.waitFolders(1)
	session, _ := sessionIn(t, x, x.folders()[0])
	turn := startAs(t, x, x.tok, session, boxAgent(t, x, "Open", "none"), "hi").Turn
	tmp := ""
	for _, kv := range readReport(t, filepath.Join(folder, "report.json")).Env {
		if v, ok := strings.CutPrefix(kv, "TMPDIR="); ok {
			tmp = filepath.Clean(v)
		}
	}
	if mine := x.turnTempsOf(home); filepath.Dir(tmp) != mine {
		t.Fatalf("the turn's TMPDIR is %q, want one in %s", tmp, mine)
	}
	if err := os.WriteFile(filepath.Join(tmp, "left"), []byte("by a cut-off turn"), 0o600); err != nil {
		t.Fatal(err)
	}
	rn.kill()
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the cut-off turn's agent to end", func() bool {
		ps, err := proctag.List()
		return err == nil && !slices.ContainsFunc(ps, func(p proctag.Proc) bool { return p.Turn == turn })
	})
	if _, err := os.Lstat(filepath.Join(tmp, "left")); err != nil {
		t.Fatalf("the cut-off turn's temp folder before the restart: %v, want it left", err)
	}
	x.startSweepRunner(t, home, folder)
	waitFor(t, "the restarted runner to clear the cut-off turn's temp folder", func() bool {
		_, err := os.Lstat(tmp)
		return errors.Is(err, os.ErrNotExist)
	})
}
