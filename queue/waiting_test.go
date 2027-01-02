package queue

import (
	"encoding/json"
	"testing"
	"time"
)

// 2026-12-09 (#333): a runner starts its attempt before the turn starts,
// so the job is running while its turn has not started. Waiting keeps it
// until the runner reports turn.created. With Copy that was 88 s on WSL 2
// in which no list showed the turn; without Copy (0.7.7) the stretch is
// shorter and the list was still empty for it.
func TestWaitingKeepsARunningJobUntilItsTurnStarts(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 1)
	j := job(t, q, "")
	_, a := take(t, q, r)
	if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
		t.Fatal(err)
	}
	waiting, err := q.Waiting(DefaultTeam)
	if err != nil || len(waiting) != 1 || waiting[0].ID != j.ID || waiting[0].State != Running {
		t.Fatalf("waiting before the turn starts: %+v, %v; want the running job", waiting, err)
	}
	if _, _, err := q.AddEvents(r.ID, a.ID, a.Number, 1, []AttemptEvent{{Seq: 1, Time: time.Now(), Kind: "turn.created",
		Data: json.RawMessage(`{"session":"s","turn":"` + a.ID + `"}`)}}); err != nil {
		t.Fatal(err)
	}
	if waiting, err = q.Waiting(DefaultTeam); err != nil || len(waiting) != 0 {
		t.Fatalf("waiting once the turn started: %+v, %v; want none", waiting, err)
	}
}
