//go:build integration

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/staysup/agentbus/testwait"
)

// One command adds a machine and leaves it connected (#997): agentbus join with
// a code, on a machine with a home of its own and no folder named, goes on as
// its runner, and a turn runs there. SIGTERM ends it as it ends agentbus runner.
// A second join beside it starts no second runner and leaves the code unused.
func TestXProcOneCommandAddsAMachine(t *testing.T) {
	t.Parallel()
	x := startServer(t)
	home, report := realTemp(t), filepath.Join(t.TempDir(), "report.json")
	// A codex that says what it was started with, as the runner's probe starts it.
	tools, probed := t.TempDir(), filepath.Join(t.TempDir(), "probed")
	if err := os.WriteFile(filepath.Join(tools, "codex"), []byte("#!/bin/sh\nenv > "+probed+".$$ && mv "+probed+".$$ "+probed+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := append(ownEnv(t).Environ(), "HOME="+home, "XDG_DATA_HOME=", runnerHomeEnv+"=",
		"PATH="+tools+string(os.PathListSeparator)+fakeAgentDir(t)+string(os.PathListSeparator)+ownEnv(t).Getenv("PATH"),
		"ABTEST_FAKE_AGENT=1", `ABTEST_FAKE_STDOUT={"type":"result","session_id":"s1","result":"done"}`, "ABTEST_FAKE_OUT="+report, "ABTEST_FAKE_AUTH_EXIT=0")
	code := joinCodeOf(t, x, "")

	// Joined and not run yet (-add-only, on a machine of its own): control says so,
	// with the command, and the machine is no answer to where a folder is.
	lone := exec.Command(x.bin, "join", x.base, "-name", "lone", addOnly)
	lone.Env = append(ownEnv(t).Environ(), runnerFolderEnv(t.TempDir()), joinCodeEnv+"="+joinCodeOf(t, x, ""))
	if out, err := lone.CombinedOutput(); err != nil {
		t.Fatalf("join %s: %v\n%s", addOnly, err, out)
	}
	var l struct {
		Runners []struct {
			Name           string
			Online         bool
			NeverConnected bool   `json:"never_connected"`
			NotRunning     string `json:"not_running"`
		}
	}
	if code, b := x.get("/api/v0/runners"); code != 200 || json.Unmarshal(b, &l) != nil {
		t.Fatalf("the machines: %d %s", code, b)
	}
	if want := "lone has joined, but its runner is not running. Run on it: `agentbus runner -server " + x.base + "`. If it joined with AGENTBUS_RUNNER_HOME set, set that first."; len(l.Runners) != 1 || l.Runners[0].Online || !l.Runners[0].NeverConnected || l.Runners[0].NotRunning != want {
		t.Errorf("a machine that joined and never ran: %+v, want %q", l.Runners, want)
	}
	_, cmd, done := x.spawnProc(t, "join", []string{"join", x.base, "-name", "second"}, append(env, joinCodeEnv+"="+code), reRunnerReady)
	folderTurn(t, x, realTemp(t))
	if b, err := os.ReadFile(report); err != nil || bytes.Contains(b, []byte(code)) {
		t.Errorf("what the agent was started with: %v, or it holds the join code", err)
	}

	waitFor(t, "the runner's probe of codex", func() bool { _, err := os.Stat(probed); return err == nil })
	if b, err := os.ReadFile(probed); err != nil || !bytes.Contains(b, []byte("PATH=")) || bytes.Contains(b, []byte(code)) || bytes.Contains(b, []byte(joinCodeEnv)) {
		t.Errorf("what the probe of a tool was started with: %v, or it holds the join code", err)
	}

	again := joinCodeOf(t, x, x.folders()[0].Machine)
	join := func(args ...string) (string, error) {
		c := exec.Command(x.bin, append([]string{"join", x.base, "-name", "second"}, args...)...)
		c.Env = append(env, joinCodeEnv+"="+again)
		out, err := c.CombinedOutput()
		return string(out), err
	}
	if out, err := join(); err == nil || !strings.Contains(out, "runs already") || strings.Contains(out, again) {
		t.Errorf("a join beside the running runner: %v\n%s", err, out)
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	testwait.Recv2(t, "join to end on SIGTERM", done)
	if err := cmd.Wait(); err != nil {
		t.Errorf("join ended on SIGTERM: %v, want as agentbus runner does", err)
	}
	// The code is unused still: the machine is added with it, and no runner starts.
	out, err := join(addOnly)
	if err != nil || !strings.Contains(out, "Start the runner with: ") || !strings.Contains(out, "runner -server "+x.base+" -name second\n") || !strings.Contains(out, serviceDoc) {
		t.Errorf("join %s: %v\n%s", addOnly, err, out)
	}
}
