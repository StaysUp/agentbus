//go:build integration

package queue

import (
	"testing"

	"github.com/staysup/agentbus/testwait"
)

// The reporter is held by a channel, not a timing guess. Its worker must not
// hold a queue query or the scheduler's goroutine while it waits.
func TestBlockedRefusalPublisherDoesNotBlockSchedulingAndStopsBetweenItems(t *testing.T) {
	// The package test timeout owns a stuck worker and its queue together.
	// Event waits never close the database beneath a goroutine still using it.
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
		testwait.Recv(t, "the publisher to stop before queue cleanup", stopped)
		if schedulingStarted {
			testwait.Recv(t, "scheduling to stop before queue cleanup", schedulingDone)
		}
	})
	go func() {
		defer close(stopped)
		NewRefusalPublisher(x.q, DefaultTeam).Run(stop, nil)
	}()
	testwait.Recv(t, "the publisher to reach the saved notice", entered)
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
	if err := testwait.Recv(t, "ordinary scheduling while the reporter is held", scheduled); err != nil {
		t.Fatal(err)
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
	testwait.Recv(t, "the publisher to stop after its in-flight callback returned", stopped)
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
