package jobs

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// The sweep keeps its cursor between ticks. A cancellation after a wall-clock
// correction must still reach the record and wake the session watching it.
// No runner or model is needed: queued cancellations are control's own work.
func TestReconcileAfterClockMovesBackDelivers(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), func() time.Time { return now }, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	makeTurn := func() queue.Job {
		t.Helper()
		j, _, err := q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}, queue.Links{})
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	first := makeTurn()
	if _, err := q.Cancel(queue.DefaultTeam, first.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * TurnEndedGrace)
	_, cursor, err := RecordTurnEnds(q, st, nil, now.Add(-TurnEndedGrace), 200)
	if err != nil || cursor == nil {
		t.Fatalf("first reconcile: cursor %+v, %v", cursor, err)
	}
	target, child := makeTurn(), makeTurn()
	if _, err := q.RegisterWatchOn(queue.DefaultTeam, queue.OnTurnCompleted, queue.OnFilter{Session: child.Session},
		target.Session, queue.OnReportDone, "", queue.Maker{}, nil, st.Last()); err != nil {
		t.Fatal(err)
	}
	now = now.Add(-time.Minute)
	if _, err := q.Cancel(queue.DefaultTeam, child.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * TurnEndedGrace)
	q.ReadReplyWith(func(_, _ string) (string, error) { return "", nil })
	read := func(kind string, after int64, limit int) ([]queue.RecordEvent, error) {
		recs, err := st.After(after, store.Filter{Only: true, Kinds: []string{kind}}, limit)
		var out []queue.RecordEvent
		for _, r := range recs {
			var e event.Event
			if err := json.Unmarshal(r.Data, &e); err != nil {
				return nil, err
			}
			out = append(out, queue.RecordEvent{ID: e.ID, Seq: r.Seq, Turn: e.Turn, Time: e.Time})
		}
		return out, err
	}
	for range 3 {
		_, cursor, err = RecordTurnEnds(q, st, cursor, now.Add(-TurnEndedGrace), 200)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := q.FireWatchOns(queue.DefaultTeam, read, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
	}
	if ended, err := st.TurnEnded(child.Turn); err != nil || !ended {
		t.Errorf("cancelled job has no turn.ended after three sweep ticks: ended=%v, %v", ended, err)
	}
	list, err := q.List(queue.DefaultTeam, queue.Filter{Session: target.Session}, 10)
	if err != nil {
		t.Fatal(err)
	}
	deliveries := 0
	for _, j := range list {
		if j.Links.ResultOf != nil && j.Links.ResultOf.Job == child.ID {
			deliveries++
		}
	}
	if deliveries != 1 {
		t.Errorf("cancelled child's result delivered %d times, want once", deliveries)
	}
}
