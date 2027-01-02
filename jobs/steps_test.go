package jobs

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// stored keeps what recordTurnEnded appends.
type stored struct{ evs []event.Event }

func (s *stored) AppendOnce(e event.Event) (bool, error) {
	s.evs = append(s.evs, e)
	return true, nil
}

// A turn whose setup failed carries on its turn.ended the steps its runner
// reported in its finish, copied as they are (#1033). A finish of an older
// runner has none, and neither does the turn.ended; nor does that of a turn
// that ran, whatever its result holds.
func TestATurnEndedCarriesTheStepsOfAFailedSetup(t *testing.T) {
	steps := []event.TurnStep{{Step: event.StepWait, MS: 5}, {Step: event.StepHistory, MS: 61000, Reads: 7, Bytes: 700}}
	withSteps, _ := json.Marshal(queue.Result{Refused: "control's record of this session could not be read", Status: 503, Steps: steps})
	older := json.RawMessage(`{"refused":"control's record of this session could not be read","status":503}`)
	j := queue.Job{ID: "j1", Kind: queue.KindTurn, Turn: "t_1", Session: "s1"}
	for _, c := range []struct {
		name   string
		result json.RawMessage
		state  string
		reason string
		want   []event.TurnStep
	}{
		{"a failed setup", withSteps, queue.TurnFailed, queue.ReasonSetup, steps},
		{"an older runner's failed setup", older, queue.TurnFailed, queue.ReasonSetup, nil},
		{"a turn that ran", withSteps, queue.TurnCompleted, "", nil},
	} {
		var s stored
		if _, err := recordTurnEnded(&s, j, c.result, c.state, c.reason, time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)); err != nil || len(s.evs) != 1 {
			t.Fatalf("%s: %v, %d events", c.name, err, len(s.evs))
		}
		if got := s.evs[0].Steps; fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s: turn.ended steps %+v, want %+v", c.name, got, c.want)
		}
	}
}
