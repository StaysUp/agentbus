//go:build integration

package main

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testchild"
	"github.com/staysup/agentbus/testwait"
)

// A real service in its own process holds its data folder: agentbus record,
// another process, refuses to compact or swap its record, by the store's
// lock, and the service goes on answering.
func TestXProcRecordRefusesWhileAServiceRuns(t *testing.T) {
	t.Parallel()
	x := startServer(t)
	for _, args := range [][]string{{"record", "compact"}, {"record", "swap"}} {
		cmd := exec.Command(x.bin, args...)
		cmd.Env = append(os.Environ(), "AGENTBUS_HOME="+x.serverHome)
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "holds this record's lock") {
			t.Fatalf("agentbus %s beside a running service: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	if code, b := x.get("/api/v0/turns"); code != 200 {
		t.Fatalf("the service after the refusals: %d %s", code, b)
	}
	for _, f := range []string{compactNew, compactReceipt, compactBackup} {
		if _, err := os.Stat(x.serverHome + "/" + f); err == nil {
			t.Fatalf("a refused run left %s", f)
		}
	}
}

// A Ctrl-C ends a swap where it is, as the default does: swap takes no
// signals (only compact does, to remove what it wrote). The swap waits for
// the record's lock, which this test holds, and with
// AGENTBUS_TEST_RECORD_LOCK=hold it waits with no end, so it is still there
// however late the interrupt comes; it comes once the swap says it waits,
// and the swap ends by it, with no file renamed. The child is listed with
// testchild, so a swap that ignores the interrupt is ended (SIGQUIT, with
// its stacks) before the test binary's -timeout, and the test fails on how
// it ended instead of hanging.
func TestXProcRecordSwapStopsOnInterrupt(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	rec := filepath.Join(home, "events.db")
	recordWith(t, rec, "t1")
	st, err := store.Open(rec)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cmd := exec.Command(agentbusBinary(t), "record", "swap")
	cmd.Env = append(os.Environ(), "AGENTBUS_HOME="+home, "AGENTBUS_TEST_RECORD_LOCK=hold")
	testchild.Prepare(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			testchild.Log(t.Logf, "record swap", sc.Text())
		}
	}()
	child := testchild.Add("record swap", cmd.Process.Pid, drained, "")
	waited := false
	t.Cleanup(func() {
		if !waited {
			child.Quit()
			_ = cmd.Wait()
		}
		child.Remove()
	})
	said := make(chan bool, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if strings.Contains(sc.Text(), "the record's lock is held") {
				said <- true
				return
			}
		}
		said <- false
	}()
	if !testwait.Recv(t, "swap says the lock is held", said) {
		t.Fatal("swap ended before it waited for the lock")
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	<-drained
	err = cmd.Wait()
	waited = true
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("swap after an interrupt: %v", err)
	}
	if ws, ok := ee.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGINT {
		t.Fatalf("swap did not end by the interrupt: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, compactBackup)); err == nil {
		t.Fatal("an interrupted swap renamed the record")
	}
}
