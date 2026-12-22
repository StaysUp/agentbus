package queue

import (
	"testing"
	"time"
)

// A start sent again renews the lease, as a heartbeat does. The runner sends
// no heartbeat before it has a start's answer (runner.work), so while control
// answers its starts too slowly for the runner to hear (seen 2026-12-15, CI
// run 49515800048, macOS: each start outlived the runner's 10 s client), the
// starts it sends again are the only calls control hears from it. A lease
// counted from the first start ran out under them, and the turn of a runner
// that never stopped calling ended failed, runner_lost.
func TestStartAgainRenewsTheLease(t *testing.T) {
	q, c := open(t)
	r := runner(t, q, 1)
	j := job(t, q, "")
	_, a := take(t, q, r)
	if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
		t.Fatalf("start: %v", err)
	}
	// Each start sent again comes short of the lease, and together they
	// outlast it.
	step := lease * 2 / 3
	for i := range 3 {
		c.add(step)
		sa, _, err := q.Start(r.ID, a.ID, a.Number, lease)
		if err != nil {
			t.Fatalf("start sent again %d, %s after the one before: %v", i+1, step, err)
		}
		if want := c.now().Add(lease); !sa.LeaseUntil.Equal(want) {
			t.Fatalf("start sent again %d: lease until %s, want %s", i+1, sa.LeaseUntil, want)
		}
	}
	if s := state(t, q, j.ID); s.State != Running {
		t.Fatalf("the job is %s, want running", s.State)
	}
	// A runner that goes silent still loses its attempt, a lease after the
	// last start control heard.
	c.add(lease + time.Second)
	if n, err := q.Sweep(); err != nil || n != 1 {
		t.Fatalf("sweep a lease after the last start: settled %d, %v", n, err)
	}
	if s := state(t, q, j.ID); s.State != Failed || s.Reason != ReasonRunnerLost {
		t.Fatalf("the job is %s (%s), want failed, runner_lost", s.State, s.Reason)
	}
}
