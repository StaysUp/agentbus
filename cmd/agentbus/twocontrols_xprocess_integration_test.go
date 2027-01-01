//go:build integration

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// twoControls is a machine with its own home, on which agentbus up runs with no
// runner folder named, and a second control on another machine. env is what a
// person's terminal on the machine has.
func twoControls(t *testing.T) (up, second *xproc, env []string, first string) {
	t.Helper()
	second = startServer(t)
	loginFake(t)
	home := ownEnv(t).Getenv("HOME")
	first = filepath.Join(home, ".local", "share", runnerFolderName)
	env = append(ownEnv(t).Environ(), usedHome(t, filepath.Join(home, "control")), "XDG_DATA_HOME=", runnerHomeEnv+"=",
		"PATH="+fakeAgentDir(t)+string(os.PathListSeparator)+ownEnv(t).Getenv("PATH"),
		"ABTEST_FAKE_AGENT=1", `ABTEST_FAKE_STDOUT={"type":"result","session_id":"s1","result":"done"}`,
		"ANTHROPIC_BASE_URL=", "OPENAI_BASE_URL=")
	up = &xproc{t: t, bin: second.bin, serverHome: filepath.Join(home, "control")}
	t.Cleanup(func() { waitRunnerGoneAt(t, first) })
	addr, _, _ := up.spawnProc(t, "up", []string{"up", "-listen", "127.0.0.1:0"}, env, reListening)
	up.base, up.tok = "http://"+addr, readToken(t, up.serverHome)
	return up, second, env, first
}

// joinCodeOf makes a join code at x, for machine ("" for a new one).
func joinCodeOf(t *testing.T, x *xproc, machine string) string {
	t.Helper()
	var body any
	if machine != "" {
		body = map[string]string{"machine": machine}
	}
	var c struct{ Code string }
	if code, raw := x.post("/api/v0/runners/codes", body); code != 200 || json.Unmarshal(raw, &c) != nil || c.Code == "" {
		t.Fatalf("make a join code: %d", code)
	}
	return c.Code
}

// A machine that runs agentbus up joins a second control, with no folder named,
// and works for both at once: each has a runner folder of its own, and up's is
// the one it had (#998).
func TestXProcAMachineWithUpWorksForASecondControl(t *testing.T) {
	t.Parallel()
	up, second, env, first := twoControls(t)
	mine, theirs := realTemp(t), realTemp(t)
	folderTurn(t, up, mine)
	before, err := os.ReadFile(filepath.Join(stateOf(first), runnerState))
	if err != nil {
		t.Fatal(err)
	}

	join := exec.Command(up.bin, "join", second.base, addOnly, "-name", "laptop")
	join.Env = append(env, joinCodeEnv+"="+joinCodeOf(t, second, ""))
	if out, err := join.CombinedOutput(); err != nil {
		t.Fatalf("join: %v\n%s", err, out)
	}
	second.spawnProc(t, "runner:laptop", []string{"runner", "-server", second.base, "-name", "laptop"}, env, reRunnerReady)

	folderTurn(t, second, theirs)
	folderTurn(t, up, mine)
	if after, _ := os.ReadFile(filepath.Join(stateOf(first), runnerState)); string(after) != string(before) {
		t.Error("the join changed the identity of up's runner")
	}
	beside, _ := filepath.Glob(first + "-*")
	if len(beside) != 1 || !signedIn(stateOf(beside[0])) || strings.Contains(beside[0], "ctl_") {
		t.Errorf("runner folders beside up's: %q, want the second control's", beside)
	}
}

// A machine that joined with 0.8.0 has the first folder, which does not say whose it is.
// Its runner starts there for its own control, which knows it by a proof of its token, and
// another control is not taken for it.
func TestXProcAFolderFromBefore081IsFound(t *testing.T) {
	t.Parallel()
	x, other := startServer(t), startServer(t)
	home := realTemp(t)
	first := filepath.Join(home, ".local", "share", runnerFolderName)
	env := append(ownEnv(t).Environ(), "HOME="+home, "XDG_DATA_HOME=", runnerHomeEnv+"=", "PATH="+fakeAgentDir(t)+string(os.PathListSeparator)+ownEnv(t).Getenv("PATH"))
	join := exec.Command(x.bin, "join", x.base, "-name", "older", addOnly)
	join.Env = append(append([]string{}, env...), runnerFolderEnv(first), joinCodeEnv+"="+joinCodeOf(t, x, ""))
	if out, err := join.CombinedOutput(); err != nil {
		t.Fatalf("join: %v\n%s", err, out)
	}
	if err := os.Remove(filepath.Join(stateOf(first), controlFile)); err != nil {
		t.Fatal(err)
	}
	wrong := exec.Command(x.bin, "runner", "-server", other.base)
	wrong.Env = env
	if out, err := wrong.CombinedOutput(); err == nil || !strings.Contains(string(out), "has not joined this control") {
		t.Errorf("the runner for a control it never joined: %v\n%s", err, out)
	}
	x.spawnProc(t, "runner:older", []string{"runner", "-server", x.base}, env, reRunnerReady)
	if m, ok := readMark(stateOf(first)); !ok || m.Control == "" {
		t.Error("the folder does not say whose it is, once its runner ran")
	}
}

// A machine that joined with AGENTBUS_RUNNER_HOME set is told how to start by a command
// that cannot name that folder. Run as it is in a fresh terminal, it finds no join, and says
// to set the folder, as the sentence it came from does. With the folder set it runs.
func TestXProcTheCommandOfAMachineWithItsOwnFolder(t *testing.T) {
	t.Parallel()
	x := startServer(t)
	home, chosen := realTemp(t), realTemp(t)
	env := append(ownEnv(t).Environ(), "HOME="+home, "XDG_DATA_HOME=", runnerHomeEnv+"=", "PATH="+fakeAgentDir(t)+string(os.PathListSeparator)+ownEnv(t).Getenv("PATH"))
	set := append(append([]string{}, env...), runnerFolderEnv(chosen))
	join := exec.Command(x.bin, "join", x.base, "-name", "mine", addOnly)
	join.Env = append(append([]string{}, set...), joinCodeEnv+"="+joinCodeOf(t, x, ""))
	if out, err := join.CombinedOutput(); err != nil {
		t.Fatalf("join: %v\n%s", err, out)
	}
	code, b := x.get("/api/v0/runners")
	var l struct {
		Runners []struct {
			NotRunning string `json:"not_running"`
		}
	}
	if code != 200 || json.Unmarshal(b, &l) != nil || len(l.Runners) != 1 {
		t.Fatalf("the machines: %d %s", code, b)
	}
	says := l.Runners[0].NotRunning
	parts := strings.Split(says, "`")
	if len(parts) != 3 || !strings.Contains(parts[2], runnerHomeEnv) || strings.Contains(says, chosen) {
		t.Fatalf("what to run: %q, want one command, and after it the folder's variable with no path", says)
	}
	args := strings.Fields(parts[1])[1:]
	fresh := exec.Command(x.bin, args...)
	fresh.Env = env
	if out, err := fresh.CombinedOutput(); err == nil || !strings.Contains(string(out), "has not joined this control") || !strings.Contains(string(out), "If it joined with "+runnerHomeEnv) {
		t.Errorf("the command in a fresh terminal: %v\n%s", err, out)
	}
	x.spawnProc(t, "runner:mine", args, set, reRunnerReady)
}
