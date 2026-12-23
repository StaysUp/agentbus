//go:build integration && linux

package proctag

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/testwait"
)

// With "threads" the holder's main thread exits and its others run on. An
// init runs on the main thread, and exit(2) ends only the thread that calls it.
func init() {
	if os.Getenv(holdEnv) == "threads" {
		runtime.LockOSThread()
		_, _, _ = syscall.Syscall(syscall.SYS_EXIT, 0, 0, 0)
	}
}

// A process whose main thread has exited while others run is listed with its
// tag and its command line, and is stopped.
func TestStopsAProcessWhoseMainThreadEnded(t *testing.T) {
	turn := id(t, "t_")
	pid := detached(t, Env(turn, ""), "threads")
	dir := "/proc/" + strconv.Itoa(pid)
	testwait.Until(t, "the holder's main thread to end", func() bool { return state(dir) == "Z" })
	if liveThread(dir) == "" {
		t.Fatal("no other thread of the holder runs: the test shows nothing")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, ok := listed(t, pid)
	if !ok || p.Turn != turn {
		t.Fatalf("listed %t as %+v, want turn %s", ok, p, turn)
	}
	if len(p.Args) == 0 || filepath.Base(p.Args[0]) != filepath.Base(exe) {
		t.Fatalf("its command line %q, want this test binary", p.Args)
	}
	if st := Stop(func(p Proc) bool { return p.Turn == turn }, 200*time.Millisecond); st != (Stopped{Signalled: 1}) {
		t.Fatalf("Stop: %+v, want 1 signalled, none left", st)
	}
	testwait.Until(t, "the holder to end", func() bool { _, ok := startAt(dir); return !ok })
}
