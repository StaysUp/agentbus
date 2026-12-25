//go:build integration

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// reachCopy turns p, a path in a copy of the runner cmd started on its folder
// root, into the path that reaches it from the test. On Linux a runner in its
// own mount namespace (userns_linux.go) mounts its overlay copies there only:
// from outside, p is the empty mount point, and the copy is at
// /proc/<pid>/root/<p>, by the pid of the process in the namespace, a child of
// cmd. Anywhere else it is p.
//
// Ask for each read and write, never keep the answer: a runner started again
// has another pid. The runner must be running, since a stopped one has nothing
// mounted, and every path under its pid would read as gone.
func reachCopy(t *testing.T, cmd *exec.Cmd, root, p string) string {
	t.Helper()
	if !held(filepath.Join(stateOf(root), "events.db.lock")) {
		t.Fatalf("the runner of %s is not running, so nothing reaches its copy %s", root, p)
	}
	if runtime.GOOS != "linux" {
		return p
	}
	pid := inNamespace(t, cmd.Process.Pid)
	if pid == 0 {
		return p
	}
	return filepath.Join("/proc", strconv.Itoa(pid), "root") + p
}

// inNamespace is the process a runner started as pid runs in when that is a
// mount namespace of its own: its child with the same command line and another
// mount namespace. 0 when the runner runs as pid itself.
func inNamespace(t *testing.T, pid int) int {
	t.Helper()
	read := func(pid int) (cmdline, mnt string, err error) {
		dir := filepath.Join("/proc", strconv.Itoa(pid))
		b, err := os.ReadFile(filepath.Join(dir, "cmdline"))
		if err != nil {
			return "", "", err
		}
		mnt, err = os.Readlink(filepath.Join(dir, "ns", "mnt"))
		return string(b), mnt, err
	}
	line, outside, err := read(pid)
	if err != nil {
		t.Fatalf("the runner's process %d: %v", pid, err)
	}
	all, err := filepath.Glob("/proc/[0-9]*/status")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range all {
		b, err := os.ReadFile(f)
		if err != nil || !strings.Contains(string(b), "\nPPid:\t"+strconv.Itoa(pid)+"\n") {
			continue // ended meanwhile, or another's child
		}
		child, err := strconv.Atoi(filepath.Base(filepath.Dir(f)))
		if err != nil {
			t.Fatal(err)
		}
		if l, mnt, err := read(child); err == nil && l == line && mnt != outside {
			return child
		}
	}
	return 0
}
