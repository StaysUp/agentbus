//go:build integration

package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/staysup/agentbus/testchild"
	"github.com/staysup/agentbus/testwait"
)

// The runner's own folder (DESIGN_packages 16.12, tests 1, 2 and 5), with
// control and a separate runner process each.

// upWithRunnerFolder starts up with both folders named: control's data
// folder home and the runner's own root, with the wall's stand-in on
// PATH. It answers control.
func upWithRunnerFolder(t *testing.T, bin, home, root, addr string) (*xproc, *upProc) {
	t.Helper()
	loginFake(t)
	env := append(ownEnv(t).Environ(),
		usedHome(t, home), runnerFolderEnv(root),
		"PATH="+fakeAgentDir(t, "claude")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"ABTEST_FAKE_AGENT=1", "ABTEST_FAKE_STDOUT=done", "ABTEST_FAKE_WRITE=made.txt=ran",
		"ANTHROPIC_BASE_URL=", "OPENAI_BASE_URL=",
	)
	up := startUp(t, bin, "up", addr, env)
	return &xproc{t: t, bin: bin, serverHome: home, base: "http://" + up.addr, tok: readToken(t, home)}, up
}

// folderTurn runs one turn in folder, typed by its path, and answers the turn
// and its session.
func folderTurn(t *testing.T, x *xproc, folder string, machine ...string) turnStart {
	t.Helper()
	body := map[string]any{"folder": folder, "agent": "claude", "prompt": "hi"}
	if len(machine) > 0 {
		body["machine"] = machine[0]
	}
	code, st := x.startTurnX(body)
	if code/100 != 2 {
		t.Fatalf("the turn: %d %+v", code, st)
	}
	x.waitTurnEnd(st.Turn, "completed")
	return st
}

// 1. Control's data folder holds nothing of the runner, and nothing of it is
// beside control's folder: up's built-in runner keeps its store in state/
// and makes no copy.
func TestXProcControlFolderHoldsNothingOfTheRunner(t *testing.T) {
	t.Parallel()
	bin := agentbusBinary(t)
	home, root, folder := filepath.Join(t.TempDir(), "agentbus"), filepath.Join(t.TempDir(), "runner"), realTemp(t)
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { waitRunnerGoneAt(t, root) })
	x, _ := upWithRunnerFolder(t, bin, home, root, "")
	folderTurn(t, x, folder)
	for _, name := range []string{"runner", "runner.json", "folders.json", "outbox", "finishes", "homes-made", "walls", "blob-cache", "connector", "turn-folders"} {
		if _, err := os.Lstat(filepath.Join(home, name)); err == nil {
			t.Errorf("control's data folder holds the runner's %s", name)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, "logs", "runner.log")); err == nil {
		t.Error("control's data folder holds the runner's log")
	}
	if _, err := os.Lstat(home + "-copies"); err == nil {
		t.Errorf("%s-copies was made beside control's data folder", home)
	}
	real, _ := filepath.EvalSymlinks(root)
	for _, f := range []string{"state/events.db", "state/runner.json", "state/folders.json", "state/logs/runner.log"} {
		if _, err := os.Stat(filepath.Join(real, f)); err != nil {
			t.Errorf("the runner's folder lacks %s: %v", f, err)
		}
	}
	copies, _ := filepath.Glob(filepath.Join(real, "work", "copies", "ws_*"))
	if len(copies) != 0 {
		t.Errorf("the runner's copies: %q, want none made", copies)
	}
}

// waitRunnerGoneAt waits for up's built-in runner with its own folder at
// root to leave.
func waitRunnerGoneAt(t *testing.T, root string) {
	t.Helper()
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return
	}
	waitFor(t, "the built-in runner leaves", func() bool { return !held(filepath.Join(stateOf(real), "events.db.lock")) })
}

// 5. Each part goes alone: with the runner's folder removed, control keeps
// every session and turn, and the runner starts again as a new machine.
func TestXProcRunnerFolderGoesAlone(t *testing.T) {
	t.Parallel()
	bin := agentbusBinary(t)
	home, root, folder := filepath.Join(t.TempDir(), "agentbus"), filepath.Join(t.TempDir(), "runner"), realTemp(t)
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { waitRunnerGoneAt(t, root) })
	x, up1 := upWithRunnerFolder(t, bin, home, root, "")
	addr := up1.addr
	first := folderTurn(t, x, folder)
	var machine string
	waitFor(t, "the runner's folder on control", func() bool {
		fs := x.folders()
		if len(fs) > 0 {
			machine = fs[0].Machine
		}
		return machine != ""
	})
	up1.stop(t)
	waitRunnerGoneAt(t, root)
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(real); err != nil {
		t.Fatal(err)
	}

	x, _ = upWithRunnerFolder(t, bin, home, root, addr)
	if !slices.Contains(x.sessionIDs(), first.Session) {
		t.Fatalf("control lost session %s with the runner's folder", first.Session)
	}
	if s := x.turnState(first.Turn); s != "completed" {
		t.Fatalf("control's turn %s reads %q after the runner's folder went", first.Turn, s)
	}
	// The runner enrolls as a new machine; the old one stays listed until
	// the person removes it.
	var fresh string
	waitFor(t, "the runner as a new machine", func() bool {
		code, raw := x.get("/api/v0/runners")
		var l struct {
			Runners []struct {
				Machine string `json:"machine"`
			} `json:"runners"`
		}
		if code != 200 || json.Unmarshal(raw, &l) != nil {
			return false
		}
		for _, r := range l.Runners {
			if r.Machine != "" && r.Machine != machine {
				fresh = r.Machine
			}
		}
		return fresh != ""
	})
	// Its turn works in the folder itself.
	second := folderTurn(t, x, folder, fresh)
	if b, err := os.ReadFile(filepath.Join(folder, "made.txt")); err != nil || string(b) != "ran" {
		t.Fatalf("the new machine's turn did not run in the folder: %q %v (turn %s)", b, err, second.Turn)
	}
	if _, err := os.Stat(filepath.Join(real, "state", "runner.json")); err != nil {
		t.Fatalf("the runner did not enroll again in its folder: %v", err)
	}
}

// upRefused starts agentbus up on addr with env and answers its own lines
// once it has exited without listening. An up that listens fails the test.
func upRefused(t *testing.T, bin, addr string, env []string, args ...string) []string {
	t.Helper()
	cmd := exec.Command(bin, append([]string{"up", "-listen", addr}, args...)...)
	cmd.Env = env
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = io.Discard
	testchild.Prepare(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	child := testchild.Add("up:refused", cmd.Process.Pid, done, "")
	var said []string
	listened := false
	go func() {
		defer close(done)
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			testchild.Log(t.Logf, "up:refused", sc.Text())
			said = append(said, sc.Text())
			if !listened && reListening.MatchString(sc.Text()) {
				listened = true
				_ = cmd.Process.Signal(syscall.SIGTERM)
			}
		}
	}()
	testwait.Recv(t, "the second up to exit", done)
	_ = cmd.Wait()
	child.Remove()
	if listened {
		t.Fatalf("a second up started on the runner folder of another control:\n%s", strings.Join(said, "\n"))
	}
	return said
}

// A runner folder serves one control. Two installs kept apart by
// AGENTBUS_HOME alone share the default runner folder: the second up, of
// another build, is refused, names the variable to set, and leaves the folder
// as it was, while the first one's runner runs there and after the first
// install has stopped. The first control's runner goes on taking its turns,
// and comes back as the same machine. (2026-12-17, macOS, 1045631: the second
// up started, its build retired the first one's runner, and its own runner
// replaced the identity in the folder; the first control's turns waited as
// submitted.)
func TestXProcSecondUpIsRefusedTheRunnerFolderOfAnother(t *testing.T) {
	t.Parallel()
	bin := agentbusBinary(t)
	home, second := filepath.Join(t.TempDir(), "agentbus"), filepath.Join(t.TempDir(), "agentbus")
	root, folder := filepath.Join(t.TempDir(), "runner"), realTemp(t)
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { waitRunnerGoneAt(t, root) })
	x, up1 := upWithRunnerFolder(t, bin, home, root, "")
	addr := strings.TrimPrefix(x.base, "http://")
	folderTurn(t, x, folder)
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	kept := map[string]string{}
	for _, name := range []string{runnerState, buildFile} {
		b, err := os.ReadFile(filepath.Join(stateOf(real), name))
		if err != nil {
			t.Fatal(err)
		}
		kept[name] = string(b)
	}
	want := "the runner folder " + real + " belongs to another agentbus: this one never enrolled the runner in it. Set AGENTBUS_RUNNER_HOME to an absolute path to give this one a runner folder of its own"
	// -replay=false makes the second up another build, as another install is.
	refused := func(when string) {
		t.Helper()
		said := strings.Join(upRefused(t, bin, "127.0.0.1:0", append(ownEnv(t).Environ(),
			"AGENTBUS_HOME="+second, runnerFolderEnv(root),
			"ANTHROPIC_BASE_URL=", "OPENAI_BASE_URL="), "-replay=false"), "\n")
		if !strings.Contains(said, want) {
			t.Fatalf("%s, the second up did not say why it was refused:\n%s", when, said)
		}
		for name, was := range kept {
			b, _ := os.ReadFile(filepath.Join(stateOf(real), name))
			if string(b) != was {
				t.Fatalf("%s, the refused up changed the runner folder's %s", when, name)
			}
		}
	}

	refused("while the first one's runner runs")
	// The first control's runner was not retired: it takes the next turn.
	if err := os.Remove(filepath.Join(folder, "made.txt")); err != nil {
		t.Fatal(err)
	}
	st := folderTurn(t, x, folder)
	if b, err := os.ReadFile(filepath.Join(folder, "made.txt")); err != nil || string(b) != "ran" {
		t.Fatal("the first control's turn did not run after the second up was refused")
	}
	log, _ := os.ReadFile(filepath.Join(stateOf(real), "logs", "runner.log"))
	if strings.Contains(string(log), "runner.retiring") {
		t.Fatalf("the first control's runner retired:\n%s", log)
	}

	up1.stop(t)
	waitRunnerGoneAt(t, root)
	refused("with the first install stopped")
	// The first install comes back as the machine it was, and its session
	// takes its next turn on that machine.
	x, _ = upWithRunnerFolder(t, bin, home, root, addr)
	code, next := x.startTurnX(map[string]any{"session": st.Session, "agent": "claude", "prompt": "hi"})
	if code/100 != 2 {
		t.Fatalf("the first control's session took no turn after its restart: %d", code)
	}
	x.waitTurnEnd(next.Turn, "completed")
	if b, _ := os.ReadFile(filepath.Join(stateOf(real), runnerState)); string(b) != kept[runnerState] {
		t.Fatal("the first control's runner did not come back as the machine it was")
	}
}
