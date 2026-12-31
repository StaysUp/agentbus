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
			want := "stopped"
			if failed {
				want += ". Review cleanup failed"
			}
			if err != nil || got.Error != want || string(got.ErrorOf) != string(res.ErrorOf) ||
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
			var msg string
			if stopped {
				msg = at.stoppedSetupResult().Error
			} else {
				res := at.refusedStart(&run.Refusal{Status: 409, Msg: "refused"})
				if res.Status != 409 || !strings.HasPrefix(res.Refused, "refused") {
					t.Fatal("lost start refusal")
				}
				msg = res.Refused
			}
			if calls != 1 || strings.Contains(msg, "/private") || strings.Contains(msg, "cleanup failed") != failed {
				t.Fatalf("release before finish: %d calls, result %q", calls, msg)
			}
			// A stop racing the start refusal must retain the diagnostic.
			if next := at.stoppedSetupResult(); calls != 1 || strings.Contains(next.Error, "cleanup failed") != failed {
				t.Fatalf("second stop: %d calls, result %q", calls, next.Error)
			}
		}
	}
}

func TestReviewReleaseAfterTurn(t *testing.T) {
	t.Parallel()
	done, released := make(chan struct{}), make(chan struct{})
	at := &attempt{reviewRelease: func() error {
		select {
		case <-done:
		default:
			t.Error("removed a live checkout")
		}
		close(released)
		return nil
	}}
	at.releaseReviewAfter(done)
	at.releaseReview()
	close(done)
	testwait.Recv2(t, "release after the turn", released)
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
			for _, msg := range []string{refusal.Refused, at.stoppedSetupResult().Error} {
				if strings.Contains(msg, "/private") || strings.Contains(msg, "cleanup failed") != failed {
					t.Errorf("unsafe or missing diagnostic: %q", msg)
				}
			}
		}
	}
}
