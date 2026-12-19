package run

import (
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/store"
)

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
	if _, err := New(Config{Store: st}); err != nil {
		t.Fatal(err)
	}
	if c, err := st.Continuation("s"); err != nil || !c.Known || c.Open {
		t.Fatalf("after New: %+v %v", c, err)
	}
}

// A command line the system refuses as too long (E2BIG, as a prompt over
// 128 KiB as one argument is on Linux) says so, so the person knows to send
// a shorter one; any other failure to start keeps its own reason (#516).
func TestStartSaysCommandLineTooLong(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{&os.PathError{Op: "fork/exec", Path: "/bin/agy", Err: syscall.E2BIG}, tooLongToStart},
		{&os.PathError{Op: "fork/exec", Path: "/bin/agy", Err: syscall.ENOENT}, "the agent could not be started"},
		{errors.New("other"), "the agent could not be started"},
	} {
		var rs runs
		code, why, lt := rs.start(exec.Command("agy"), func() error { return c.err }, "s-1", "t-1", nil)
		if code != http.StatusInternalServerError || why != c.want || lt != nil {
			t.Errorf("start with %v = %d %q %v, want 500 %q", c.err, code, why, lt, c.want)
		}
	}
}
