//go:build integration && linux

package proctag

import (
	"os"
	"os/exec"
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

// A process an AgentBus of 0.7.8 left running in its runner's user namespace
// is found by its tag and stopped from outside it, as a runner of 0.8,
// which makes no namespace, reads the machine's processes. A runner of 0.7.8
// made one at each start (CLONE_NEWUSER with the person's own id mapped, as
// here), and its turns' processes stayed in it once the runner had gone: the
// shell that starts the holder here is in the namespace and exits. The
// namespace's owner is the person's user, so a process of that user outside
// it reads the environment of those inside (user_namespaces(7)). Where no
// namespace can be made the test skips: no runner made one there either.
func TestStopsAProcessLeftInAUserNamespace(t *testing.T) {
	ns := func() *syscall.SysProcAttr {
		return &syscall.SysProcAttr{
			Setsid:      true,
			Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
			UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
			GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}},
		}
	}
	probe := exec.Command("/bin/sh", "-c", "exit 0")
	probe.SysProcAttr = ns()
	if err := probe.Run(); err != nil {
		t.Skipf("no user namespace can be made here (%v), so no runner of 0.7.8 left a process in one", err)
	}
	turn, ws := id(t, "t_"), id(t, "ws_")
	pid := detachedWith(t, Env(turn, ws), "", ns())
	own, _ := os.Readlink("/proc/self/ns/user")
	theirs, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/ns/user")
	if err != nil || theirs == own {
		t.Fatalf("the holder's user namespace %q (%v), this test's %q: the test shows nothing", theirs, err, own)
	}
	p, ok := listed(t, pid)
	if !ok || p.Turn != turn || p.Workspace != ws {
		t.Fatalf("the holder in a namespace: listed %t as %+v, want turn %s and workspace %s", ok, p, turn, ws)
	}
	if st := Stop(func(p Proc) bool { return p.Turn == turn }, 200*time.Millisecond); st != (Stopped{Signalled: 1}) {
		t.Fatalf("Stop: %+v, want 1 signalled, none left", st)
	}
	dir := "/proc/" + strconv.Itoa(pid)
	testwait.Until(t, "the holder to end", func() bool { _, ok := startAt(dir); return !ok })
}
