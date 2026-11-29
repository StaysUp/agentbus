//go:build integration

package main

// Control's lease on a running turn counts the time control was running, not
// the time it was away (queue.ExtendLeasesWhenAway), across processes: control and a
// runner of their own, stopped for longer than the 30 s lease and then let go
// on, as a machine that sleeps stops them, or control alone stopped while its
// runner goes on. The turn ends as its agent ended it, and the runner never
// stopped the agent. A runner that stays away is another matter: it loses its
// turn a lease after it should have answered (queue.TestControlAwayDoesNotKeepADeadRunner).

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/jobs"
)

func TestXProcTurnSurvivesControlBeingStoppedPastTheLease(t *testing.T) {
	for _, tc := range []struct {
		name       string
		stopRunner bool
	}{
		{"control and its runner stopped", true},
		{"control alone stopped", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel() // its own control, runner and data folder
			folder := t.TempDir()
			x := startServer(t, "claude")
			mark := filepath.Join(t.TempDir(), "stopped")
			ran := filepath.Join(t.TempDir(), "ran")
			release := filepath.Join(t.TempDir(), "go")
			// The runner stays one process: outside a user namespace there is no
			// wrapper in front of it, so the process stopped below is the runner.
			x.setAgentEnv("AGENTBUS_USERNS=off", "AGENTBUS_FAKE_WAIT="+release, "AGENTBUS_FAKE_WAIT_S=300",
				"AGENTBUS_FAKE_TERM_MARK="+mark, "AGENTBUS_FAKE_MARK="+ran, "AGENTBUS_FAKE_STDOUT=done")
			x.addRunner("far", folder)
			fs := x.folders()
			code, st := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref, "machine": fs[0].Machine,
				"prompt": "hello", "isolate": true})
			if code/100 != 2 || st.Turn == "" {
				t.Fatalf("start: %d %+v", code, st)
			}
			waitForN(t, "the turn's agent runs", 30*time.Second, func() bool { _, err := os.Stat(ran); return err == nil })

			pids := []int{x.pids["server"]}
			if tc.stopRunner {
				pids = append(pids, x.pids["runner:far"])
			}
			cont := func() {
				for _, pid := range pids {
					_ = syscall.Kill(pid, syscall.SIGCONT)
				}
			}
			t.Cleanup(cont)
			for _, pid := range pids {
				if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
					t.Fatal(err)
				}
				waitForN(t, "the process to be stopped", 5*time.Second, func() bool { return stopped(pid) })
			}
			time.Sleep(jobs.Lease + 5*time.Second)
			cont()
			if err := os.WriteFile(release, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if state, why := waitEndedState(t, x, st.Turn, 90*time.Second); state != "finished" {
				t.Fatalf("the turn ended %s (%s) after control was stopped %s and went on, want finished", state, why, jobs.Lease+5*time.Second)
			}
			if _, err := os.Stat(mark); err == nil {
				t.Fatal("the runner stopped the agent of a turn control still held")
			}
		})
	}
}

// stopped says process pid is stopped (state T), as SIGSTOP leaves it: a stop
// that reached a wrapper and not the process that does the work would not show
// here.
func stopped(pid int) bool {
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	return err == nil && strings.HasPrefix(strings.TrimSpace(string(out)), "T")
}
