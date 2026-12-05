//go:build integration

package queue

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

// The reporter is held by a channel, not a timing guess. Its worker must not
// hold a queue query or the scheduler's goroutine while it waits.
func TestBlockedRefusalPublisherDoesNotBlockSchedulingAndStopsBetweenItems(t *testing.T) {
	// A broken worker can also hang the joins in cleanup. Keep its queue and
	// goroutines in one child: a timeout stops that whole owner, rather than
	// closing the database while an abandoned goroutine may still use it.
	if os.Getenv("AGENTBUS_TEST_REFUSAL_PUBLISHER_CHILD") != "1" {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0],
			"-test.run=^TestBlockedRefusalPublisherDoesNotBlockSchedulingAndStopsBetweenItems$",
			"-test.timeout=20s", "-test.v")
		cmd.Env = append(os.Environ(), "AGENTBUS_TEST_REFUSAL_PUBLISHER_CHILD=1", "TMPDIR="+t.TempDir())
		cmd.WaitDelay = time.Second
		out, err := cmd.CombinedOutput()
		if ctx.Err() != nil {
			t.Fatalf("the publisher test child did not stop:\n%s", out)
		}
		if err != nil {
			t.Fatalf("the publisher test child failed:\n%s", out)
		}
		return
	}
	x := newReportRig(t, OnReportDone)
	a := x.start(x.builder)
	x.end(a, x.builder, Finished)
	bad, err := x.q.RegisterOn(DefaultTeam, OnTurnCompleted, "t_refused_1", "s_bad", "", Maker{})
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range []string{"t_refused_1", "t_refused_2"} {
		if _, err := x.q.keepRefusal(bad.ID, bad.Session, Job{Turn: turn}, "removed", nil); err != nil {
			t.Fatal(err)
		}
	}
	entered, release, stopped := make(chan struct{}), make(chan struct{}), make(chan struct{})
	stop := make(chan struct{})
	schedulingDone := make(chan struct{})
	schedulingStarted := false
	calls := 0
	x.q.ReportRefusedWith(func(Refusal) error {
		calls++
		if calls == 1 {
			close(entered)
			<-release
		}
		return nil
	})
	// Cleanup also unblocks a failing assertion, before the queue is closed.
	released, stopSent := false, false
	t.Cleanup(func() {
		if !stopSent {
			close(stop)
		}
		if !released {
			close(release)
		}
		<-stopped
		if schedulingStarted {
			<-schedulingDone
		}
	})
	go func() {
		defer close(stopped)
		NewRefusalPublisher(x.q, DefaultTeam).Run(stop, nil)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the publisher did not reach the saved notice")
	}
	scheduled := make(chan error, 1)
	schedulingStarted = true
	go func() {
		defer close(schedulingDone)
		for range 2 {
			if _, err := x.q.FireOns(DefaultTeam, jobEnded(x.q), nil, nil, nil); err != nil {
				scheduled <- err
				return
			}
			if _, err := x.q.FireWatchOns(DefaultTeam, x.read, nil, nil, nil); err != nil {
				scheduled <- err
				return
			}
		}
		scheduled <- nil
	}()
	select {
	case err := <-scheduled:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a blocked reporter held up ordinary scheduling")
	}
	if len(x.heard()) != 1 {
		t.Fatalf("healthy session heard %d results, want one", len(x.heard()))
	}
	close(stop)
	stopSent = true
	select {
	case <-stopped:
		t.Fatal("the worker returned while its callback was still in flight")
	default:
	}
	close(release)
	released = true
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the worker did not stop after its in-flight callback returned")
	}
	if calls != 1 {
		t.Fatalf("stop allowed %d reporter calls, want only the in-flight item", calls)
	}
	var first, second bool
	if err := x.q.db.QueryRow(`SELECT refusal IS NULL FROM on_fires WHERE on_id = ? AND key = 't_refused_1'`, bad.ID).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if err := x.q.db.QueryRow(`SELECT refusal IS NOT NULL FROM on_fires WHERE on_id = ? AND key = 't_refused_2'`, bad.ID).Scan(&second); err != nil {
		t.Fatal(err)
	}
	if !first || !second {
		t.Fatalf("stop: first acknowledged=%t second pending=%t", first, second)
	}
}
