package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/runner/checkout"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
)

func TestReviewStoppedFinish(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		cancel, shutdown, timeout bool
		status, reason            string
	}{
		{true, false, false, queue.Cancelled, ""},
		{false, true, false, queue.Failed, ReasonRunnerStopped},
		{false, false, true, queue.Failed, queue.ReasonTimeout},
		{true, true, true, queue.Failed, ReasonRunnerStopped},
	} {
		for _, failed := range []bool{false, true} {
			at := &attempt{reviewRelease: func() error {
				if failed {
					return errors.New("remove /private/repo")
				}
				return nil
			}}
			at.releaseReview()
			res := queue.Result{Error: "stopped", ErrorOf: mustJSON(event.ErrorOf{Author: event.ErrorTurn})}
			f := at.turnFinish(res, c.cancel, c.shutdown, c.timeout, false)
			got, err := queue.ReadResult(f.Result)
			if err != nil || got.Error != "stopped" || got.ReviewCleanupDeferred || got.ReviewCleanupFailed != failed || string(got.ErrorOf) != string(res.ErrorOf) ||
				f.Status != c.status || f.Reason != c.reason || got.TimedOut != c.timeout {
				t.Errorf("finish %+v, result %s", c, f.Result)
			}
		}
	}
}

func TestReviewSetupRelease(t *testing.T) {
	t.Parallel()
	for _, stopped := range []bool{false, true} {
		for _, failed := range []bool{false, true} {
			calls := 0
			at := &attempt{reviewRelease: func() error {
				calls++
				if failed {
					return errors.New("remove /private/repo")
				}
				return nil
			}}
			if (&Runner{}).setupStopped(t.Context(), at) || calls != 0 {
				t.Fatal("a checkout still needed for launch was removed")
			}
			var res queue.Result
			if stopped {
				res = at.stoppedSetupResult()
				if res.Error != "the turn was stopped before it started" {
					t.Fatal("lost stop diagnostic")
				}
			} else {
				res = at.refusedStart(&run.Refusal{Status: 409, Msg: "refused"})
				if res.Status != 409 || res.Refused != "refused" {
					t.Fatal("lost start refusal")
				}
			}
			if calls != 1 || res.ReviewCleanupFailed != failed {
				t.Fatalf("release before finish: %d calls, result %+v", calls, res)
			}
			// A stop racing the start refusal must retain the diagnostic.
			if next := at.stoppedSetupResult(); calls != 1 || next.ReviewCleanupFailed != failed {
				t.Fatalf("second stop: %d calls, result %q", calls, next.Error)
			}
		}
	}
}

func TestReviewReleaseAfterTurn(t *testing.T) {
	t.Parallel()
	for _, cause := range []error{nil, checkout.ErrCleanup} {
		done, released := make(chan struct{}), make(chan struct{})
		at := &attempt{reviewRelease: func() error {
			select {
			case <-done:
			default:
				t.Error("removed a live checkout")
			}
			close(released)
			return cause
		}}
		result := at.unendedResult("s", done)
		at.releaseReview()
		close(done)
		testwait.Recv2(t, "release after the turn", released)
		got, err := queue.ReadResult(mustJSON(result))
		if err != nil || !got.ReviewCleanupDeferred || got.ReviewCleanupFailed || got.Session != "s" || got.Error != "the turn was stopped and had not ended in time" {
			t.Errorf("deferred removal: %+v, %v", got, err)
		}
	}
}

func TestReviewImmediateCleanupAtStop(t *testing.T) {
	t.Parallel()
	done := make(chan struct{})
	if got := (&attempt{}).unendedResult("s", done); got.ReviewCleanupDeferred || got.ReviewCleanupFailed {
		t.Error("a turn without a checkout reported cleanup")
	}
	// The turn can finish between the stop wait expiring and release.
	close(done)
	for _, cause := range []error{nil, checkout.ErrCleanup} {
		calls := 0
		at := &attempt{reviewRelease: func() error { calls++; return cause }}
		got := at.unendedResult("s", done)
		at.releaseReview()
		if calls != 1 || got.ReviewCleanupDeferred || got.ReviewCleanupFailed != (cause != nil) {
			t.Errorf("immediate removal: %d calls, %+v", calls, got)
		}
	}
}

func TestReviewSetupFailure(t *testing.T) {
	t.Parallel()
	for _, cause := range []error{context.Canceled, errors.New("missing commit")} {
		for _, failed := range []bool{false, true} {
			var log []string
			r := &Runner{cfg: Config{Logf: func(format string, args ...any) {
				log = append(log, fmt.Sprintf(format, args...))
			}}}
			at := &attempt{job: queue.Job{ID: "j_1"}}
			err := fmt.Errorf("/private/repo: %w", cause)
			if failed {
				err = errors.Join(err, checkout.ErrCleanup)
			}
			refusal := r.reviewFailure(at, err)
			if failed && (len(log) != 1 || log[0] != "review cleanup failed for job j_1") || !failed && len(log) != 0 {
				t.Errorf("cleanup log: %v", log)
			}
			stop := at.stoppedSetupResult()
			if refusal.ReviewCleanupFailed != failed || stop.ReviewCleanupFailed != failed {
				t.Fatal("lost cleanup diagnostic")
			}
			for _, msg := range []string{refusal.Refused, stop.Error} {
				if strings.Contains(msg, "/private") || msg == "" || strings.Contains(msg, "cleanup failed") {
					t.Errorf("unsafe or missing diagnostic: %q", msg)
				}
			}
		}
	}
}

// run.ended can be successful before the checkout is removed. Only the
// job finish tells control how the whole review ended.
func TestReviewCleanupFinish(t *testing.T) {
	t.Parallel()
	for _, exit := range []int{0, 1} {
		for _, fail := range []bool{false, true} {
			at := &attempt{reviewRelease: func() error {
				if fail {
					return checkout.ErrCleanup
				}
				return nil
			}}
			at.releaseReview()
			res := queue.Result{Session: "s1", ExitCode: &exit, State: store.TurnCompleted}
			status, reason := queue.Finished, ""
			if exit != 0 {
				res.State = store.TurnFailed
				res.Error = strings.Repeat("x", event.ErrorLineMax)
				res.ErrorOf = mustJSON(event.ErrorOf{Author: event.ErrorTurn})
				status, reason = queue.Failed, queue.ReasonAgent
			}
			f := at.turnFinish(res, false, false, false, false)
			if err := queue.CheckFinish(queue.Job{Kind: queue.KindTurn}, f); err != nil {
				t.Fatal(err)
			}
			want, state := res.Error, res.State
			if fail {
				status, reason, state = queue.Failed, queue.ReasonReviewCleanup, store.TurnFailed
				if want == "" {
					want = "review cleanup failed"
				}
			}
			got, err := queue.ReadResult(f.Result)
			if err != nil || got.State != state || got.Error != want || string(got.ErrorOf) != string(res.ErrorOf) || got.ReviewCleanupFailed != fail ||
				got.ExitCode == nil || *got.ExitCode != exit || f.Status != status || f.Reason != reason {
				t.Errorf("exit %d, cleanup failed %t: %+v, %s", exit, fail, f, f.Result)
			}
		}
	}
}
