//go:build integration && linux

package main

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
)

// leftInNamespace starts a detached holder carrying tag in a user namespace of
// its own, as a runner of 0.7.8 left its turns' processes: it made one at each
// start, with the person's own id mapped, and what its turns left stayed in it
// once the runner had gone. It answers the holder's pid, or 0 where no program
// may make a user namespace, so no runner of 0.7.8 made one either.
func leftInNamespace(t *testing.T, tag []string) int {
	t.Helper()
	attr := func() *syscall.SysProcAttr {
		return &syscall.SysProcAttr{
			Setsid:      true,
			Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
			UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
			GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}},
		}
	}
	probe := exec.Command("/bin/sh", "-c", "exit 0")
	probe.SysProcAttr = attr()
	if err := probe.Run(); err != nil {
		t.Logf("no user namespace can be made here (%v): no process is left in one", err)
		return 0
	}
	pid := taggedWith(t, attr(), tag...)
	own, _ := os.Readlink("/proc/self/ns/user")
	if theirs, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/ns/user"); err != nil || theirs == own {
		t.Fatalf("the holder's user namespace %q (%v), this test's %q: the test shows nothing", theirs, err, own)
	}
	return pid
}
