//go:build integration

package run

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// A PID can still exist after its process exits: without an init reaper,
// RunCommand's orphaned child stays a zombie. Presence alone is not liveness.
func waitCommandChild(pid int, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	for {
		running, err := commandChildRunning(ctx, pid)
		if err != nil {
			return err
		}
		if !running {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the background child %d still runs after its command ended", pid)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func commandChildRunning(ctx context.Context, pid int) (bool, error) {
	if err := syscall.Kill(pid, 0); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return false, nil
		}
		return false, fmt.Errorf("inspect child %d: %w", pid, err)
	}
	cmd := exec.CommandContext(ctx, "ps", "-o", "stat=", "-p", strconv.Itoa(pid))
	cmd.WaitDelay = 100 * time.Millisecond
	out, err := cmd.Output()
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	state := strings.TrimSpace(string(out))
	if err == nil {
		// ps STAT on Linux and macOS: one run state, then optional flags.
		// Darwin can report H (halted) or ? (unknown Mach state), including
		// ?E while exiting. Neither confirms termination; keep waiting.
		valid := len(state) > 0 && strings.ContainsRune("RSDTtIWUPXZH?", rune(state[0]))
		if len(state) > 0 {
			for _, flag := range state[1:] {
				valid = valid && strings.ContainsRune("+<>AELNSsVWXl", flag)
			}
		}
		if valid {
			return state[0] != 'Z', nil
		}
		err = fmt.Errorf("unexpected ps state %q", state)
	}
	// The child may disappear between kill and ps. A failed observation is
	// otherwise an error, not evidence that cleanup succeeded.
	if probe := syscall.Kill(pid, 0); errors.Is(probe, syscall.ESRCH) {
		return false, nil
	}
	return false, fmt.Errorf("inspect child %d with ps: %w", pid, err)
}

// Wait is deliberately delayed for the zombie fixture. Once also lets the
// disappearance fixture reap concurrently without racing cleanup's Wait.
func commandChildFixture(t *testing.T, name string, args ...string) (*exec.Cmd, func()) {
	t.Helper()
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	wait := func() { once.Do(func() { _ = cmd.Wait() }) }
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		wait()
	})
	return cmd, wait
}

func TestWaitCommandChild(t *testing.T) {
	t.Run("zombie and reaped", func(t *testing.T) {
		cmd, wait := commandChildFixture(t, "sh", "-c", "exit 42")
		if err := waitCommandChild(cmd.Process.Pid, 5*time.Second); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(cmd.Process.Pid, 0); err != nil {
			t.Fatalf("the fixture must still be unreaped: %v", err)
		}
		wait()
		if cmd.ProcessState.ExitCode() != 42 {
			t.Fatalf("fixture exit: %v", cmd.ProcessState)
		}
		if err := waitCommandChild(cmd.Process.Pid, time.Second); err != nil {
			t.Fatalf("reaped child: %v", err)
		}
	})
	for _, stopped := range []bool{false, true} {
		t.Run(fmt.Sprintf("live stopped=%t", stopped), func(t *testing.T) {
			cmd, _ := commandChildFixture(t, "sleep", "30")
			if stopped {
				if err := cmd.Process.Signal(syscall.SIGSTOP); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				for {
					out, err := exec.CommandContext(ctx, "ps", "-o", "stat=", "-p", strconv.Itoa(cmd.Process.Pid)).Output()
					if err != nil {
						t.Fatal(err)
					}
					if strings.HasPrefix(strings.TrimSpace(string(out)), "T") {
						break
					}
					if ctx.Err() != nil {
						t.Fatalf("fixture did not stop: %q", out)
					}
					time.Sleep(20 * time.Millisecond)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if running, err := commandChildRunning(ctx, cmd.Process.Pid); err != nil || !running {
				t.Fatalf("live child: running=%t, err=%v", running, err)
			}
			if err := waitCommandChild(cmd.Process.Pid, 100*time.Millisecond); err == nil {
				t.Fatal("cleanup assertion accepted a live child")
			}
		})
	}
	for _, tc := range []struct{ body, want string }{
		{"printf '?E'", ""},
		{"printf H", ""},
		{"exit 2", "exit status 2"},
		{"exit 0", "unexpected ps state"},
		{"printf Zgarbage", "unexpected ps state"},
		{"printf 'S\\nZ\\n'", "unexpected ps state"},
		{"exec /bin/sleep 30", "context deadline exceeded"},
	} {
		t.Run("ps "+tc.body, func(t *testing.T) {
			cmd, _ := commandChildFixture(t, "sleep", "30")
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "ps"), []byte("#!/bin/sh\n"+tc.body+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir)
			if tc.want == "" {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if running, err := commandChildRunning(ctx, cmd.Process.Pid); err != nil || !running {
					t.Fatalf("nonterminal state: running=%t, err=%v", running, err)
				}
				return
			}
			timeout := 5 * time.Second
			if strings.HasPrefix(tc.body, "exec ") {
				timeout = 100 * time.Millisecond
			}
			if err := waitCommandChild(cmd.Process.Pid, timeout); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
	t.Run("ps unavailable", func(t *testing.T) {
		cmd, _ := commandChildFixture(t, "sleep", "30")
		t.Setenv("PATH", t.TempDir())
		if err := waitCommandChild(cmd.Process.Pid, time.Second); err == nil || !strings.Contains(err.Error(), "inspect child") {
			t.Fatalf("want an inspection error, got %v", err)
		}
	})
	t.Run("disappears during ps", func(t *testing.T) {
		cmd, wait := commandChildFixture(t, "sleep", "30")
		go wait()
		dir := t.TempDir()
		// Wait reaps our child after this stand-in for ps kills it. The
		// second presence check must distinguish this from a broken ps.
		body := fmt.Sprintf("#!/bin/sh\nkill -KILL %d\nwhile kill -0 %d 2>/dev/null; do :; done\nexit 1\n", cmd.Process.Pid, cmd.Process.Pid)
		if err := os.WriteFile(filepath.Join(dir, "ps"), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		if err := waitCommandChild(cmd.Process.Pid, 5*time.Second); err != nil {
			t.Fatal(err)
		}
		wait()
	})
}
