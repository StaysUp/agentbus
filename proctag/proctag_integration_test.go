//go:build integration && (darwin || linux)

package proctag

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/proctest"
	"github.com/staysup/agentbus/testwait"
)

// holdEnv makes this test binary a holder: it runs until a signal ends it,
// and with "ignore" it ignores SIGTERM. A Go binary, not one of Apple's:
// macOS 13 (Darwin 22.1.0, 2026-12-10) leaves the environment of a
// platform binary such as /bin/sleep out of KERN_PROCARGS2.
const holdEnv = "PROCTAG_TEST_HOLD"

func TestMain(m *testing.M) {
	if how := os.Getenv(holdEnv); how != "" {
		if how == "ignore" {
			signal.Ignore(syscall.SIGTERM)
		}
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGUSR2)
		for {
			<-c
		}
	}
	os.Exit(m.Run())
}

// detached starts a holder that has left everything a process tree tracks:
// the shell starts in a session of its own, starts the holder in the
// background and exits, so the holder has parent 1 and a session whose
// leader is gone. Only its environment still says whose it is. how is
// "ignore" for a holder that ignores SIGTERM. It returns the holder's pid.
func detached(t *testing.T, env []string, how string) int {
	t.Helper()
	pid := detachedWith(t, env, how, &syscall.SysProcAttr{Setsid: true})
	// The shell writes the pid before that process is the helper. Until its exec it is
	// a copy of the shell: its command line is the shell's, and macOS shows its
	// environment to no one.
	exe, _ := os.Executable()
	testwait.Until(t, "the detached process to be this test's helper", func() bool {
		p, ok := listed(t, pid)
		return ok && len(p.Args) > 0 && filepath.Base(p.Args[0]) == filepath.Base(exe)
	})
	return pid
}

// detachedWith is detached with the shell started by attr, such as in a
// namespace of its own.
func detachedWith(t *testing.T, env []string, how string, attr *syscall.SysProcAttr) int {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if how == "" {
		how = "term"
	}
	env = append(env, holdEnv+"="+how)
	pidFile := filepath.Join(t.TempDir(), "pid")
	sh := exec.Command("/bin/sh", "-c", `(exec "$0") >/dev/null 2>&1 </dev/null & echo $! > `+pidFile+".new && mv "+pidFile+".new "+pidFile, exe)
	var base []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "AGENTBUS_") {
			base = append(base, kv)
		}
	}
	sh.Env = append(base, env...)
	sh.SysProcAttr = attr
	if err := sh.Run(); err != nil {
		t.Fatal(err)
	}
	testwait.Until(t, "the pid file", func() bool { _, err := os.Stat(pidFile); return err == nil })
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	return pid
}

func id(t *testing.T, prefix string) string {
	t.Helper()
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func listed(t *testing.T, pid int) (Proc, bool) {
	t.Helper()
	ps, err := List()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.PID == pid {
			return p, true
		}
	}
	return Proc{}, false
}

// A detached process is found by its tag and stopped; a process of another
// turn is left alone. One that ignores SIGTERM gets SIGKILL after the grace.
func TestListAndStopDetached(t *testing.T) {
	turn, other, ws := id(t, "t_"), id(t, "t_"), id(t, "ws_")
	mine := detached(t, Env(turn, ws), "")
	stubborn := detached(t, Env(turn, ws), "ignore")
	theirs := detached(t, Env(other, ""), "")
	exe, _ := os.Executable()
	for _, pid := range []int{mine, stubborn} {
		p, ok := listed(t, pid)
		if !ok || p.Turn != turn || p.Workspace != ws {
			t.Fatalf("pid %d listed %t as %+v, want turn %s workspace %s", pid, ok, p, turn, ws)
		}
		// Its command line and start time come with its tag. The start is
		// counted from a boot time in whole seconds on Linux, so it is checked
		// to the second.
		if len(p.Args) == 0 || filepath.Base(p.Args[0]) != filepath.Base(exe) {
			t.Fatalf("pid %d's command line %q, want this test binary %s", pid, p.Args, exe)
		}
		if p.Started.IsZero() || p.Started.After(time.Now().Add(time.Second)) {
			t.Fatalf("pid %d started %v, want a time before now", pid, p.Started)
		}
	}
	if p, ok := listed(t, theirs); !ok || p.Turn != other || p.Workspace != "" {
		t.Fatalf("the other turn's process listed %t as %+v", ok, p)
	}
	if st := Stop(func(p Proc) bool { return p.Turn == turn }, 200*time.Millisecond); st != (Stopped{Signalled: 2}) {
		t.Fatalf("Stop: %+v, want 2 signalled, none left", st)
	}
	for _, pid := range []int{mine, stubborn} {
		testwait.Until(t, "the turn's process to end", func() bool { return !proctest.Alive(pid) })
	}
	if !proctest.Alive(theirs) {
		t.Fatal("another turn's process was stopped")
	}
	if st := Stop(func(p Proc) bool { return p.Workspace == ws }, time.Second); st != (Stopped{}) {
		t.Fatalf("a second Stop: %+v, want nothing signalled", st)
	}
}

// signalAt signals a process only by the start time it was read with: a pid
// whose start time is another (one another process took since the read) is
// left alone, and the one read is signalled.
func TestSignalAtChecksTheStartTime(t *testing.T) {
	turn := id(t, "t_")
	pid := detached(t, Env(turn, ""), "")
	var p Proc
	testwait.Until(t, "the holder to read as tagged", func() bool {
		var ok bool
		p, ok = listed(t, pid)
		return ok
	})
	if err := signalAt(pid, p.Start+1, syscall.SIGTERM); err != errGone {
		t.Fatalf("signalAt with another start time: %v, want errGone", err)
	}
	if _, ok := listed(t, pid); !ok {
		t.Fatal("signalAt with another start time signalled the process")
	}
	if err := signalAt(pid, p.Start, syscall.SIGTERM); err != nil {
		t.Fatalf("signalAt with its own start time: %v", err)
	}
	// A process of several threads may be out of the list a moment before
	// its last thread ends, and until then it is still there to signal.
	testwait.Until(t, "signalAt to say the ended holder is gone", func() bool {
		return signalAt(pid, p.Start, syscall.SIGTERM) == errGone
	})
}
