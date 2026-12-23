//go:build integration

package run

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/proctest"
	"github.com/staysup/agentbus/testwait"
)

// blockedShell starts /bin/sh -c line with fifo as $0, in a session of its
// own. Every shell here reads the fifo, which only this test process holds
// open for writing: the read ends when the test process closes it, at the
// test's end or when the test binary is killed, so no shell outlives it.
func blockedShell(t *testing.T, fifo, line string) (*exec.Cmd, chan error) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", line, fifo)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return cmd, done
}

// A tree dropped as a runner that stopped hard drops it is read back from
// its file and ended: Apple's /bin/sh, which carries no tag that macOS gives
// back, is stopped by the saved tree; a shell outside the tree is not.
func TestSavedTreeEndsAShellThatLostItsTree(t *testing.T) {
	dir, fifo := t.TempDir(), filepath.Join(t.TempDir(), "gate")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := os.OpenFile(fifo, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })

	_, bystanderDone := blockedShell(t, fifo, `read x < "$0"`)
	root, rootDone := blockedShell(t, fifo, `/bin/sh -c 'read x < "$0"' "$0" & read y < "$0"`)
	tree := newProcTree(root.Process.Pid, nil, func(r int, s int64) *treeFile { return newTreeFile(dir, "t_1", "ws_1", r, s) })
	path := tree.file.path
	var inner int
	testwait.Until(t, "the saved tree to name the inner shell", func() bool {
		b, err := os.ReadFile(path)
		var s savedFile
		if err != nil || json.Unmarshal(b, &s) != nil {
			return false
		}
		if len(s.Members) == 1 {
			inner = s.Members[0].PID
		}
		return inner != 0
	})
	// No kill by pid at cleanup: the closed fifo ends the shell, and a pid
	// may name another process by then.

	// The runner's tree is gone, and so is the root: the shell has parent 1.
	tree.stopOnce.Do(func() { close(tree.stop) })
	_ = root.Process.Kill()
	testwait.Recv(t, "the root to end", rootDone)

	saved, _ := loadTrees(dir, nil, t.Logf)
	if len(saved) != 1 || saved[0].Turn != "t_1" || saved[0].Workspace != "ws_1" {
		t.Fatalf("loaded %+v", saved)
	}
	if m := members(saved[0].tree); !same(m, []int{inner}) {
		t.Fatalf("members %v, want the inner shell %d", m, inner)
	}
	saved[0].End(time.Second)
	testwait.Until(t, "the inner shell to end", func() bool { return !proctest.Alive(inner) })
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the ended tree's file: %v", err)
	}
	select {
	case err := <-bystanderDone:
		t.Fatalf("the bystander shell ended: %v", err)
	default:
	}
}
