//go:build integration

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/jobs"
)

// A machine that sleeps stops control and its built-in runner together, and
// the clock goes on. Nobody is lost: when it wakes, the same processes run on.
// SIGSTOP and SIGCONT on up and its runner do the same to them, for longer
// than an attempt's lease. The agent runs in a session of its own and is not
// stopped, but it waits for a file, so it ends only after the stop. The running
// turn must still end as the agent ended it.
func TestTurnSurvivesControlAndRunnerBeingStopped(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop time.Duration
	}{
		{"10s, inside the lease", 10 * time.Second},
		{"past the lease", jobs.Lease + 5*time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) { turnSurvivesStop(t, tc.stop) })
	}
}

func turnSurvivesStop(t *testing.T, stop time.Duration) {
	bin := built(t)
	v, url := newVendor(t)
	wait := filepath.Join(t.TempDir(), "go")
	t.Setenv("AGENTBUS_FAKE_AGENT", "1")
	t.Setenv("AGENTBUS_FAKE_BODY", freshClaudeBody("one"))
	t.Setenv("AGENTBUS_FAKE_STDOUT", claudeResultA)
	t.Setenv("AGENTBUS_FAKE_EXIT", "0")
	t.Setenv("AGENTBUS_FAKE_WAIT", wait)
	t.Setenv("AGENTBUS_FAKE_WAIT_S", "300")
	t.Setenv("AGENTBUS_TEST_UPSTREAM", url)
	t.Setenv("AGENTBUS_USERNS", "off")
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	bins, home := fakeAgentDir(t, "claude"), t.TempDir()
	addr := freeAddr(t)
	p := startProc(t, bin, home, bins, "up", "-listen", addr)
	c := waitService(t, p, addr, home)
	session := c.newWorkspaceSession(map[string]any{"folder": personFolder(t), "isolate": false})

	// The agent asks the vendor, then waits for a file that is not there.
	var s started
	if code, out := c.call("POST", "/api/v0/turns", map[string]any{"session": session, "agent": "claude", "prompt": "one"}, &s); code != 202 || s.Turn == "" {
		t.Fatalf("POST /api/v0/turns: %d %s", code, out)
	}
	waitFor(t, "the turn's call to reach the vendor", func() bool {
		v.mu.Lock()
		defer v.mu.Unlock()
		return len(v.bodies) >= 1
	})
	state := func() (string, string) {
		var one struct {
			Turn struct{ State, Error string }
		}
		c.call("GET", "/api/v0/turns/"+s.Turn, nil, &one)
		return one.Turn.State, one.Turn.Error
	}
	if st, _ := state(); st != "running" {
		t.Fatalf("the turn is %s, want running", st)
	}

	log, err := os.ReadFile(filepath.Join(home, "logs", "service.log"))
	if err != nil {
		t.Fatal(err)
	}
	i := strings.LastIndex(string(log), "runner.spawned pid=")
	if i < 0 {
		t.Fatal("up's log names no runner it started")
	}
	var runnerPID int
	if _, err := fmt.Sscanf(string(log)[i+len("runner.spawned pid="):], "%d", &runnerPID); err != nil || runnerPID <= 0 {
		t.Fatalf("up's log names its runner's pid badly: %v", err)
	}

	upPID := p.cmd.Process.Pid
	cont := func() {
		syscall.Kill(-upPID, syscall.SIGCONT)
		syscall.Kill(-runnerPID, syscall.SIGCONT)
	}
	syscall.Kill(-upPID, syscall.SIGSTOP)
	syscall.Kill(-runnerPID, syscall.SIGSTOP)
	t.Cleanup(cont)
	for _, pid := range []int{upPID, runnerPID} {
		waitForN(t, "the process to be stopped", 5*time.Second, func() bool { return stopped(pid) })
	}
	time.Sleep(stop)
	cont()
	if err := os.WriteFile(wait, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if st, why := state(); st == "finished" {
			return
		} else if st == "failed" || st == "stopped" {
			t.Fatalf("the turn ended %s after control and its runner were stopped for %s and then went on: %s", st, stop, why)
		}
	}
	t.Fatal("the turn did not end")
}
