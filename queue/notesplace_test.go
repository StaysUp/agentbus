package queue

import (
	"testing"

	"github.com/staysup/agentbus/ids"
)

// Offering a turn its waiting notes, and claiming them, reads whether turns
// run in the session's workspace from control's record once for the call, not
// once for each note (noteLive); and the answer holds for every note alike.
func TestNotesReadTheirPlaceOnce(t *testing.T) {
	q, _ := open(t)
	j, a, r := running(t, q)
	reads, runs := 0, true
	q.ReadPlaceWith(func(ids.WorkspaceID) (bool, error) { reads++; return runs, nil })
	for _, text := range []string{"one", "two", "three"} {
		message(t, q, j.Session, steerSpec(j.Session, text), Links{})
	}
	reads = 0
	notes, err := q.AttemptNotes(r.ID, a.ID, a.Number)
	if err != nil || len(notes) != 3 || reads != 1 {
		t.Fatalf("offered %d notes (%v) with %d reads of the record, want 3 with 1", len(notes), err, reads)
	}
	var all []int64
	for _, n := range notes {
		all = append(all, n.ID)
	}
	reads = 0
	if got, err := q.ClaimNotes(r.ID, a.ID, a.Number, all); err != nil || len(got) != 3 || reads != 1 {
		t.Fatalf("claimed %v (%v) with %d reads of the record, want all 3 with 1", got, err, reads)
	}
	runs = false
	if notes, err := q.AttemptNotes(r.ID, a.ID, a.Number); err != nil || len(notes) != 0 {
		t.Errorf("offered %d notes (%v) where no turn runs, want none", len(notes), err)
	}
	if got, err := q.ClaimNotes(r.ID, a.ID, a.Number, all); err != nil || len(got) != 0 {
		t.Errorf("claimed %v (%v) where no turn runs, want none", got, err)
	}
}
