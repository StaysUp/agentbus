package run

import (
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/store"
)

// Stop during a launch: StopAll() must wait until run.ended is stored
// before releasing the startup WaitGroup count. start() is called with a
// blocking startCmd, and stopping is set while the child is launching.
// start() must return without hanging, and the startup count must be held
// (one Done remains for the caller to release after storing run.ended).
func TestStopDuringLaunch(t *testing.T) {
	var rs runs
	if code, _ := rs.take("s1"); code != 0 {
		t.Fatalf("take: %d", code)
	}
	defer rs.release(nil, "s1")

	launched := make(chan struct{})
	proceed := make(chan struct{})

	startCmd := func() error {
		close(launched)
		<-proceed
		return nil
	}

	// Pre-start a real command so cmd.Process is set when start() reaches
	// newProcTree on the shutdown path. The command keeps running until
	// start()'s shutdown path kills it via its ending tree. Setsid makes it
	// its own process group leader so tree.signal() can reach it.
	cmd := exec.Command("sleep", "999999")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start cmd: %v", err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil || !cmd.ProcessState.Exited() {
			_ = cmd.Process.Kill()
		}
	})

	result := make(chan struct{})
	go func() {
		rs.start(cmd, startCmd, "s1", "t1", nil, nil)
		close(result)
	}()

	select {
	case <-launched:
	case <-time.After(5 * time.Second):
		t.Fatal("startCmd never launched")
	}

	// Trigger shutdown during launch
	rs.mu.Lock()
	rs.stopping = true
	rs.mu.Unlock()
	close(proceed)

	// start() must return without hanging
	select {
	case <-result:
	case <-time.After(5 * time.Second):
		t.Fatal("start() did not return on shutdown-during-launch path")
	}

	// The startup count is still held (Engine.start releases it after
	// storing run.ended). Calling Done() once must not panic.
	rs.wg.Done()

	// After our Done, the counter must be zero: another Done panics.
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("wg counter was not zero after Done - startup count leaked")
			}
		}()
		rs.wg.Done()
	}()
}

// A session runs one turn at a time. The engine counts nothing else: how many
// turns run at once is control's to count, by lane (queue/lanes.go), so a
// runner starts every turn it takes (before 0.6.7 the engine refused a fifth
// with 429, whoever sent it).
func TestSessionRunsOneTurnAtATime(t *testing.T) {
	var rs runs
	for i := range 100 {
		if code, msg := rs.take("s" + strconv.Itoa(i)); code != 0 {
			t.Fatalf("take %d: %d %q", i, code, msg)
		}
	}
	if code, msg := rs.take("s0"); code != http.StatusConflict || msg != TurnRunning {
		t.Fatalf("a busy session: %d %q", code, msg)
	}
	rs.release(nil, "s0")
	if code, _ := rs.take("s0"); code != 0 {
		t.Fatalf("after a release: %d", code)
	}
}

// The engine closes the holds its previous process left open: that process
// can no longer report their exit.
func TestNewClosesStaleHolds(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, _, err := st.Append(event.Event{ID: "o", Kind: event.RunStarted, Session: "s", Hold: "h1", Time: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Config{TurnTempRoot: testTurnTempRoot(t), TurnTempOwner: "test", Store: st}); err != nil {
		t.Fatal(err)
	}
	if c, err := st.Continuation("s"); err != nil || !c.Known || c.Open {
		t.Fatalf("after New: %+v %v", c, err)
	}
}
