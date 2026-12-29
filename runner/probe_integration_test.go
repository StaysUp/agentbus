//go:build integration

package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/proctest"
)

// fakeProbeEnv makes the test binary a harness program that leaves a process
// running, as agy 1.5.32's status command leaves its background updater: in a
// session, and so a process group, of its own. The program appends that
// process's pid to the file the variable names, prints a version and exits.
// fakeProbeLeftEnv makes it the process left running. With 1, a SIGTERM makes
// it start one more such process (2), in a session of its own, append that
// one's pid to the file and exit: a child that appears while the stop runs
// (Codex's review of the probe fix, t_6933e9a29a7e9be7). With 2, a SIGTERM
// ends it.
const (
	fakeProbeEnv     = "RUNNER_FAKE_PROBE"
	fakeProbeLeftEnv = "RUNNER_FAKE_PROBE_LEFT"
)

func fakeProbe(pids string) {
	leave(pids, "1")
	fmt.Println("1.2.3")
	os.Exit(0)
}

// leave starts the test binary as fakeProbeLeftEnv how, in a session of its
// own, appends its pid to pids, and waits until it handles SIGTERM (it says
// so on a pipe). The file goes on in the environment as fakeProbePidsEnv.
func leave(pids, how string) {
	self, err := os.Executable()
	if err != nil {
		os.Exit(2)
	}
	cmd := exec.Command(self)
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, fakeProbeEnv+"=") || strings.HasPrefix(kv, fakeProbeLeftEnv+"=") ||
			strings.HasPrefix(kv, fakeProbePidsEnv+"=")
	}), fakeProbeLeftEnv+"="+how, fakeProbePidsEnv+"="+pids)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	ready, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		os.Exit(2)
	}
	// The pid is written as soon as the process exists. A newcomer started
	// while the stop runs can be signalled before its handler is in place
	// (seen on CI's Linux, run 50085221109): it then ends at once, which is
	// still a process the stop found and ended, and the test counts it.
	f, err := os.OpenFile(pids, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(2)
	}
	fmt.Fprintln(f, cmd.Process.Pid)
	f.Close()
	if _, err := ready.Read(make([]byte, 1)); err != nil {
		os.Exit(2)
	}
}

// fakeProbePidsEnv is the pids file, for a process a fake probe left.
const fakeProbePidsEnv = "RUNNER_FAKE_PROBE_PIDS"

func fakeProbeLeft(how string) {
	c := make(chan os.Signal, 1)
	signal.Notify(c, syscall.SIGTERM)
	os.Stdout.Write([]byte("r"))
	os.Stdout.Close()
	<-c
	if how == "1" {
		leave(os.Getenv(fakeProbePidsEnv), "2")
	}
	os.Exit(0)
}

// readPids is the pids a fake probe program wrote to path.
func readPids(t *testing.T, path string) []int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, f := range strings.Fields(string(b)) {
		n, err := strconv.Atoi(f)
		if err != nil {
			t.Fatalf("a pid: %q", f)
		}
		out = append(out, n)
	}
	return out
}

// A probe leaves nothing running: what a harness's commands started, in a
// process group of their own, has ended when the probe returns, and so has
// what those started while the probe stopped them. Each of agy's two
// commands (--version and its status command) leaves one process, and each
// of those starts one more when it gets SIGTERM. The grace is long, so every
// process ends by its SIGTERM and starts what it starts: the stop must find
// the newcomers and stop them too.
func TestProbeLeavesNothingRunning(t *testing.T) {
	t.Parallel()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pids := filepath.Join(t.TempDir(), "pids")
	// Without the fix the processes outlive the test: end them.
	t.Cleanup(func() {
		if b, err := os.ReadFile(pids); err == nil {
			for _, f := range strings.Fields(string(b)) {
				if n, err := strconv.Atoi(f); err == nil {
					_ = syscall.Kill(n, syscall.SIGKILL)
				}
			}
		}
	})
	look := func(name string) (string, error) {
		if name == "agy" {
			return self, nil
		}
		return "", exec.ErrNotFound
	}
	environ := func() []string { return append(os.Environ(), fakeProbeEnv+"="+pids) }
	hs := probeHarnesses(context.Background(), look, environ, time.Hour, t.Logf)
	i := slices.IndexFunc(hs, func(h harness.Report) bool { return h.Name == "agy" })
	if i < 0 || !hs[i].Installed || hs[i].Version != "1.2.3" {
		t.Fatalf("agy's report: %+v", hs)
	}
	left := readPids(t, pids)
	if len(left) != 4 {
		t.Fatalf("the fake started %d processes, want 4 (one a command, one more each at its SIGTERM)", len(left))
	}
	for _, pid := range left {
		if proctest.Alive(pid) {
			t.Errorf("process %d a probe's command started still runs after the probe", pid)
		}
	}
}
