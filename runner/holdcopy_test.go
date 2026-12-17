package runner

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/testwait"
)

// The one rule of a copy's line (copyHolder.waitsFor), with a command control
// declared lost whose process is still stopping, so it still holds the copy:
// a turn passes it, as control lets a turn run beside a command; every other
// kind waits until it lets go. (Review t_e820610203a4480d P1: discard, update,
// close and put-away passed it and changed the copy under the command.)
func TestOnlyATurnPassesACommandInItsCopy(t *testing.T) {
	for _, c := range []struct {
		kind   string
		passes bool
	}{
		{queue.KindTurn, true},
		{queue.KindExec, false},
		{queue.KindDiscard, false},
		{queue.KindUpdate, false},
		{queue.KindClose, false},
		{queue.KindPutAway, false},
		{"a kind added later", false},
	} {
		t.Run(c.kind, func(t *testing.T) {
			// The runner says when an attempt waits for the ones before it:
			// the test reads that, not a pause.
			waiting := make(chan struct{}, 1)
			r := &Runner{cfg: Config{Logf: func(f string, a ...any) {
				t.Logf(f, a...)
				if strings.Contains(f, "waits for") {
					waiting <- struct{}{}
				}
			}}}
			attempt := func(kind string) *attempt {
				return &attempt{r: r, job: queue.Job{ID: "job_" + kind, Kind: kind, Spec: queue.Spec{Workspace: "ws_1"}},
					stale: make(chan struct{})}
			}
			ctx := context.Background()
			stopCommand, ok := r.holdCopy(ctx, attempt(queue.KindExec)) // the lost command, still stopping
			if !ok {
				t.Fatal("the command did not get its copy")
			}
			// let is set as the command lets go; the attempt reads it the
			// moment it gets the copy, so an entry before that is seen
			// however the goroutines are scheduled.
			var let atomic.Bool
			type entry struct {
				release func()
				early   bool
			}
			got := make(chan entry, 1)
			go func() {
				release, ok := r.holdCopy(ctx, attempt(c.kind))
				if ok {
					got <- entry{release, !let.Load()}
				}
			}()
			if c.passes {
				testwait.Recv(t, "a "+c.kind+" to enter the copy beside the command", got).release()
				if len(waiting) != 0 {
					t.Fatalf("a %s waited for a command; a turn runs beside one", c.kind)
				}
				stopCommand()
				return
			}
			testwait.Recv(t, "a "+c.kind+" to wait for the command", waiting)
			let.Store(true)
			stopCommand()
			e := testwait.Recv(t, "a "+c.kind+" to enter the copy once the command let go", got)
			e.release()
			if e.early {
				t.Fatalf("a %s entered the copy while the command before it still ran", c.kind)
			}
		})
	}
}

func TestFileUploadSerializesWithClose(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// KindFile passes a running KindTurn or KindExec without waiting.
	for _, running := range []string{queue.KindTurn, queue.KindExec} {
		t.Run("passes_"+running, func(t *testing.T) {
			r := &Runner{cfg: Config{Logf: t.Logf}}
			runAt := &attempt{r: r, job: queue.Job{ID: "job_run", Kind: running, Spec: queue.Spec{Workspace: "ws_1"}}, stale: make(chan struct{})}
			releaseRun, ok := r.holdCopy(ctx, runAt)
			if !ok {
				t.Fatalf("%s did not get copy", running)
			}
			defer releaseRun()
			fileAt := &attempt{r: r, job: queue.Job{ID: "job_file", Kind: queue.KindFile, Spec: queue.Spec{FileWorkspace: "ws_1"}}, stale: make(chan struct{})}
			releaseFile, ok := r.holdCopy(ctx, fileAt)
			if !ok || fileAt.closing {
				t.Fatalf("KindFile blocked or marked closing behind %s: ok=%v closing=%v", running, ok, fileAt.closing)
			}
			releaseFile()
		})
	}

	// KindClose and KindPutAway wait for an active KindFile before proceeding.
	for _, closeKind := range []string{queue.KindClose, queue.KindPutAway} {
		t.Run(closeKind+"_waits_for_file", func(t *testing.T) {
			waiting := make(chan struct{}, 1)
			r := &Runner{cfg: Config{Logf: func(f string, a ...any) {
				t.Logf(f, a...)
				if strings.Contains(f, "waits for") {
					waiting <- struct{}{}
				}
			}}}
			fileAt := &attempt{r: r, job: queue.Job{ID: "job_file", Kind: queue.KindFile, Spec: queue.Spec{FileWorkspace: "ws_1"}}, stale: make(chan struct{})}
			releaseFile, ok := r.holdCopy(ctx, fileAt)
			if !ok {
				t.Fatal("KindFile did not get hold")
			}
			var fileDone atomic.Bool
			type entry struct {
				release func()
				early   bool
			}
			got := make(chan entry, 1)
			go func() {
				closeAt := &attempt{r: r, job: queue.Job{ID: "job_close", Kind: closeKind, Spec: queue.Spec{Workspace: "ws_1"}}, stale: make(chan struct{})}
				rel, ok := r.holdCopy(ctx, closeAt)
				if ok {
					got <- entry{rel, !fileDone.Load()}
				}
			}()
			testwait.Recv(t, closeKind+" to wait for KindFile", waiting)
			fileDone.Store(true)
			releaseFile()
			e := testwait.Recv(t, closeKind+" to proceed once KindFile released", got)
			e.release()
			if e.early {
				t.Fatalf("%s proceeded before KindFile finished", closeKind)
			}
		})
	}

	// KindFile arriving while KindClose or KindPutAway holds the workspace is
	// immediately marked closing so fileWork refuses without writing files.
	for _, closeKind := range []string{queue.KindClose, queue.KindPutAway} {
		t.Run("refused_during_"+closeKind, func(t *testing.T) {
			r := &Runner{cfg: Config{Logf: t.Logf}}
			closeAt := &attempt{r: r, job: queue.Job{ID: "job_close", Kind: closeKind, Spec: queue.Spec{Workspace: "ws_1"}}, stale: make(chan struct{})}
			releaseClose, ok := r.holdCopy(ctx, closeAt)
			if !ok {
				t.Fatalf("%s did not get hold", closeKind)
			}
			defer releaseClose()
			fileAt := &attempt{r: r, job: queue.Job{ID: "job_file", Kind: queue.KindFile, Spec: queue.Spec{FileWorkspace: "ws_1"}}, stale: make(chan struct{})}
			releaseFile, ok := r.holdCopy(ctx, fileAt)
			if !ok {
				t.Fatal("holdCopy returned ok=false")
			}
			defer releaseFile()
			if !fileAt.closing {
				t.Fatalf("expected fileAt.closing=true during active %s", closeKind)
			}
		})
	}
}
