package queue

import (
	"errors"
	"testing"
)

// A checkpoint is asked only of a running turn; its runner hears the ask on
// its heartbeat and answers it once; an answer for another turn changes
// nothing; and an ask of a turn that ends unanswered reads as not running.
func TestCheckpointAskRidesTheAttempt(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 2)
	j := job(t, q, "")
	if _, err := q.AskCheckpoint(DefaultTeam, j.Turn); !errors.Is(err, ErrTurnNotRunning) {
		t.Fatalf("an ask of a queued turn: %v, want ErrTurnNotRunning", err)
	}
	_, a := take(t, q, r)
	if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
		t.Fatal(err)
	}
	ask, err := q.AskCheckpoint(DefaultTeam, j.Turn)
	if err != nil {
		t.Fatal(err)
	}
	asks, err := q.AttemptCheckpoints(r.ID, a.ID, a.Number)
	if err != nil || len(asks) != 1 || asks[0].ID != ask || asks[0].Name == "" {
		t.Fatalf("the attempt's asks: %+v (%v)", asks, err)
	}
	if done, _, _, err := q.CheckpointAnswer(DefaultTeam, ask); err != nil || done {
		t.Fatalf("before the runner answers: done %v (%v)", done, err)
	}
	// Another turn's runner cannot answer it.
	other := job(t, q, "")
	_, oa := take(t, q, r)
	if _, _, err := q.Start(r.ID, oa.ID, oa.Number, lease); err != nil {
		t.Fatal(err)
	}
	if err := q.CheckpointsTaken(r.ID, oa.ID, oa.Number, []CheckpointTaken{{ID: ask, Checkpoint: "wrong"}}); err != nil {
		t.Fatal(err)
	}
	if done, _, _, _ := q.CheckpointAnswer(DefaultTeam, ask); done {
		t.Fatalf("turn %s answered turn %s's ask", other.Turn, j.Turn)
	}
	if err := q.CheckpointsTaken(r.ID, a.ID, a.Number, []CheckpointTaken{{ID: ask, Checkpoint: asks[0].Name}}); err != nil {
		t.Fatal(err)
	}
	if done, cp, why, err := q.CheckpointAnswer(DefaultTeam, ask); err != nil || !done || cp != asks[0].Name || why != "" {
		t.Fatalf("the answer: done %v %q %q (%v)", done, cp, why, err)
	}
	// Answered once: it is not asked again, and a second answer changes nothing.
	if asks, _ := q.AttemptCheckpoints(r.ID, a.ID, a.Number); len(asks) != 0 {
		t.Fatalf("an answered ask is asked again: %+v", asks)
	}
	if err := q.CheckpointsTaken(r.ID, a.ID, a.Number, []CheckpointTaken{{ID: ask, Error: "late"}}); err != nil {
		t.Fatal(err)
	}
	if _, cp, why, _ := q.CheckpointAnswer(DefaultTeam, ask); cp != asks[0].Name || why != "" {
		t.Fatalf("a second answer replaced the first: %q %q", cp, why)
	}
	// A turn that ends before its runner answers reads as not running.
	late, err := q.AskCheckpoint(DefaultTeam, j.Turn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.End(r.ID, a.ID, a.Number, Finish{Status: Finished}); err != nil {
		t.Fatal(err)
	}
	if done, _, why, _ := q.CheckpointAnswer(DefaultTeam, late); !done || why != ErrTurnNotRunning.Error() {
		t.Fatalf("an ask of an ended turn: done %v %q", done, why)
	}
}
