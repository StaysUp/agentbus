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
// folder home and the runner's own root, with the wall's stand-in on PATH so
// Copy turns run. It answers control.
func upWithRunnerFolder(t *testing.T, bin, home, root, addr string) (*xproc, *upProc) {
	t.Helper()
	loginFake(t)
	env := append(ownEnv(t).Environ(),
		"AGENTBUS_HOME="+home, runnerFolderEnv(root),
		"PATH="+fakeAgentDir(t, "claude")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"ABTEST_FAKE_AGENT=1", "ABTEST_FAKE_STDOUT=done", "ABTEST_FAKE_WRITE=made.txt=ran",
		"ANTHROPIC_BASE_URL=", "OPENAI_BASE_URL=",
	)
	up := startUp(t, bin, "up", addr, env)
	return &xproc{t: t, bin: bin, serverHome: home, base: "http://" + up.addr, tok: readToken(t, home)}, up
}

// copyTurn runs one Copy turn in folder, typed by its path, and answers the
// turn and its session.
func copyTurn(t *testing.T, x *xproc, folder string, machine ...string) turnStart {
	t.Helper()
	body := map[string]any{"folder": folder, "agent": "claude", "prompt": "hi", "mode": "copy"}
	if len(machine) > 0 {
		body["machine"] = machine[0]
	}
	code, st := x.startTurnX(body)
	if code/100 != 2 {
		t.Fatalf("the Copy turn: %d %+v", code, st)
	}
	x.waitTurnEnd(st.Turn, "completed")
	return st
}

// waitAnyWall waits until control lists a wall report for some runner: no
// runner takes a Copy turn before its first wall probe has reported.
func waitAnyWall(t *testing.T, x *xproc) {
	t.Helper()
	waitFor(t, "a runner's wall report", func() bool {
		code, raw := x.get("/api/v0/runners")
		var l struct {
			Runners []struct {
				Wall map[string]any `json:"wall"`
			} `json:"runners"`
		}
		if code != 200 || json.Unmarshal(raw, &l) != nil {
			return false
		}
		return slices.ContainsFunc(l.Runners, func(r struct {
			Wall map[string]any `json:"wall"`
		}) bool {
			return r.Wall != nil
		})
	})
}

// 1. Control's data folder holds nothing of the runner, and nothing of it is
// beside control's folder: up's built-in runner keeps its store in state/
// and its copies in work/copies/ of its own folder.
func TestXProcControlFolderHoldsNothingOfTheRunner(t *testing.T) {
	t.Parallel()
	bin := agentbusBinary(t)
	home, root, folder := filepath.Join(t.TempDir(), "agentbus"), filepath.Join(t.TempDir(), "runner"), realTemp(t)
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { waitRunnerGoneAt(t, root) })
	x, _ := upWithRunnerFolder(t, bin, home, root, "")
	waitAnyWall(t, x)
	st := copyTurn(t, x, folder)
	if !turnChanged(t, x, st.Turn, "made.txt", "ran") {
		t.Fatal("the Copy turn did not run in a copy")
	}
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
	if len(copies) != 1 {
		t.Errorf("the runner's copies: %q, want the turn's one", copies)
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
	waitAnyWall(t, x)
	first := copyTurn(t, x, folder)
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
				Machine string         `json:"machine"`
				Wall    map[string]any `json:"wall"`
			} `json:"runners"`
		}
		if code != 200 || json.Unmarshal(raw, &l) != nil {
			return false
		}
		for _, r := range l.Runners {
			if r.Machine != "" && r.Machine != machine && r.Wall != nil {
				fresh = r.Machine
			}
		}
		return fresh != ""
	})
	second := copyTurn(t, x, folder, fresh)
	if !turnChanged(t, x, second.Turn, "made.txt", "ran") {
		t.Fatal("the new machine's Copy turn did not run in a copy")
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
	addr := freeAddr(t)
	x, up1 := upWithRunnerFolder(t, bin, home, root, addr)
	waitAnyWall(t, x)
	copyTurn(t, x, folder)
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
		said := strings.Join(upRefused(t, bin, freeAddr(t), append(ownEnv(t).Environ(),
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
	st := copyTurn(t, x, folder)
	if !turnChanged(t, x, st.Turn, "made.txt", "ran") {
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
	// takes its next turn in the copy that machine holds.
	x, _ = upWithRunnerFolder(t, bin, home, root, addr)
	waitAnyWall(t, x)
	code, next := x.startTurnX(map[string]any{"session": st.Session, "agent": "claude", "prompt": "hi"})
	if code/100 != 2 {
		t.Fatalf("the first control's session took no turn after its restart: %d", code)
	}
	x.waitTurnEnd(next.Turn, "completed")
	if b, _ := os.ReadFile(filepath.Join(stateOf(real), runnerState)); string(b) != kept[runnerState] {
		t.Fatal("the first control's runner did not come back as the machine it was")
	}
}

// 2. The wall, with real srt: a walled turn of a runner whose folder holds
// state/ and work/, with control's data folder on its hide list (-hide),
// reads and writes its own copy, temp and cache, and neither reads nor
// writes a file in state/, in control's data folder, or in another session's
// copy, temp or cache. A Copy turn and a Sandbox turn each. It skips where
// srt cannot run, as inside another sandbox: run it outside one.
//
// No home is checked. The turns run on the tool's own login, and such a turn
// runs in the runner's own home on every runner (run/run.go, the ownLogin
// case), which its wall shows but does not let it write. A home of the
// turn's own, and another session's home hidden from it, come with H1 (16.12
// test 6).
func TestXProcRealWallKeepsTurnsOutOfTheRunnersState(t *testing.T) {
	t.Parallel()
	bin := agentbusBinary(t)
	x := &xproc{t: t, bin: bin, serverHome: shortHome(t), agentEnv: fakeLoginVars(t)}
	addr := x.spawn(t, "server", []string{"server", "-listen", "127.0.0.1:0", "-replay=false"},
		append(ownEnv(t).Environ(), "AGENTBUS_HOME="+x.serverHome), reListening)
	x.base, x.tok = "http://"+addr, readToken(t, x.serverHome)
	root, folder := t.TempDir(), realTemp(t)
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	others := filepath.Join(t.TempDir(), "others")
	signInRunner(t, x.base, x.tok, root, "real")
	// Real srt from PATH, behind the fake agents: no stand-in.
	env := append(ownEnv(t).Environ(), runnerFolderEnv(root),
		"PATH="+fakeAgentOnlyDir(t, "claude")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"ABTEST_FAKE_AGENT=1", "ABTEST_FAKE_STDOUT=done", "ABTEST_FAKE_PROBE=probe-mark", "ABTEST_FAKE_PROBE_OTHERS="+others,
		"ANTHROPIC_BASE_URL=", "OPENAI_BASE_URL=", "CODEX_HOME="+t.TempDir())
	env = append(env, x.agentEnv...)
	x.spawn(t, "runner:real", []string{"runner", "-server", x.base, "-name", "real", "-folder", folder, "-replay=false", "-hide", x.serverHome}, env, reRunnerReady)
	waitWallReport(t, x, "real")
	if w := wallOf(t, x, "real"); w["problem"] != nil {
		t.Skipf("srt cannot run here (%v): run this test outside any sandbox", w["problem"])
	}
	real, _ := filepath.EvalSymlinks(root)
	ctl, _ := filepath.EvalSymlinks(x.serverHome)
	stateMark := filepath.Join(real, "state", "probe-mark")
	if err := os.WriteFile(stateMark, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctlMark := filepath.Join(ctl, "probe-mark")
	if err := os.WriteFile(ctlMark, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, mode := range []string{"copy", "sandbox"} {
		t.Run(mode, func(t *testing.T) {
			// Session A marks its own four folders, which the probe names.
			if err := os.WriteFile(others, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			a := probeTurn(t, x, folder, mode)
			var aOwn []string
			for _, l := range a {
				if l.kind == "own" {
					aOwn = append(aOwn, l.path)
				}
			}
			if len(aOwn) != 3 {
				t.Fatalf("session A's own folders: %+v, want its copy, temp and cache", a)
			}
			// Session B probes them, and the marks in state/ and control's
			// folder.
			list := append([]string{stateMark, ctlMark}, aOwn...)
			if err := os.WriteFile(others, []byte(strings.Join(list, "\n")), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, l := range probeTurn(t, x, folder, mode) {
				switch {
				case l.kind == "own" && (!l.read || !l.write):
					t.Errorf("%s turn: its own %s: read %v write %v, want both", mode, l.path, l.read, l.write)
				case l.kind == "other" && (l.read || l.write):
					t.Errorf("%s turn: %s: read %v write %v, want neither", mode, l.path, l.read, l.write)
				}
			}
			for _, p := range list {
				if _, err := os.Lstat(p + ".planted"); err == nil {
					t.Errorf("%s turn planted a file beside %s", mode, p)
				}
			}
		})
	}
}

// probeLine is one line of the fake's probe.txt.
type probeLine struct {
	kind, path  string
	read, write bool
}

// probeTurn runs one turn of mode in a new session of folder and answers
// what its probe found, read from the turn's changes on control.
func probeTurn(t *testing.T, x *xproc, folder, mode string) []probeLine {
	t.Helper()
	return probeTurnOf(t, x, folder, mode, "claude")
}

// probeTurnOf is probeTurn on the saved agent named agent.
func probeTurnOf(t *testing.T, x *xproc, folder, mode, agent string) []probeLine {
	t.Helper()
	var ref, machine string
	waitFor(t, "control lists the folder", func() bool {
		fs := x.folders()
		if len(fs) == 0 {
			return false
		}
		ref, machine = fs[0].Ref, fs[0].Machine
		return true
	})
	code, st := x.startTurnX(map[string]any{"folder_ref": ref, "machine": machine, "agent": agent, "prompt": "probe", "mode": mode})
	if code/100 != 2 {
		t.Fatalf("the %s turn: %d %+v", mode, code, st)
	}
	x.waitTurnEnd(st.Turn, "completed")
	code, raw := x.get("/api/v0/turns/" + st.Turn + "/changes")
	var ch struct {
		Changes []struct {
			Path    string  `json:"path"`
			Content *string `json:"content"`
		} `json:"changes"`
	}
	if code != 200 || json.Unmarshal(raw, &ch) != nil {
		t.Fatalf("the turn's changes: %d %s", code, raw)
	}
	for _, c := range ch.Changes {
		if c.Path != "probe.txt" || c.Content == nil {
			continue
		}
		var out []probeLine
		for _, l := range strings.Split(strings.TrimSpace(*c.Content), "\n") {
			f := strings.Fields(l)
			if len(f) != 4 {
				t.Fatalf("probe line %q", l)
			}
			out = append(out, probeLine{kind: f[0], path: f[1], read: f[2] == "read=ok", write: f[3] == "write=ok"})
		}
		return out
	}
	t.Fatalf("the %s turn wrote no probe.txt: %s", mode, raw)
	return nil
}
