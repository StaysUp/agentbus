package jobs

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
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

// badSteps are steps no runner of this release sends, each failing the one
// check (event.CheckSteps): too many, a word of text, a long word, and a
// negative count of each kind.
func badSteps() map[string][]event.TurnStep {
	many := make([]event.TurnStep, 10_000)
	for i := range many {
		many[i] = event.TurnStep{Step: event.StepHistory, MS: 1}
	}
	return map[string][]event.TurnStep{
		"too many":           many,
		"a word of text":     {{Step: "history read from /home/ann/.aws/credentials", MS: 5}},
		"a secret for word":  {{Step: "sk-ant-api03-Qx7", MS: 5}},
		"a long word":        {{Step: strings.Repeat("a", 4096), MS: 5}},
		"negative ms":        {{Step: event.StepHistory, MS: -1}},
		"negative reads":     {{Step: event.StepHistory, MS: 1, Reads: -3, Bytes: 0}},
		"negative bytes":     {{Step: event.StepHistory, MS: 1, Reads: 1, Bytes: -9}},
		"bytes with no read": {{Step: event.StepHistory, MS: 1, Bytes: 9}},
	}
}

// Steps a runner sends on a record batch that fail the check are left out,
// and the event is stored with the rest of it; a word of the right shape
// this control does not know, from a newer runner, is kept as it is, and
// the turn goes on (#1033).
func TestControlChecksTheStepsOfARecordBatch(t *testing.T) {
	e := newOutcomeEnv(t)
	if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", AgentID: "a_0123456789abcdef", AgentBox: "none", Prompt: "x"}, queue.Links{}); err != nil {
		t.Fatal(err)
	}
	j, base := e.take(t, queue.KindTurn)
	n := 0
	post := func(kind event.Kind, steps []event.TurnStep) string {
		t.Helper()
		n++
		id := fmt.Sprintf("evt_%d", n)
		b, _ := json.Marshal(event.Event{ID: id, Kind: kind, Time: time.Now().UTC(), Session: j.Session, Turn: j.Turn, Exchange: fmt.Sprintf("x_%d", n), Steps: steps})
		if code := send(t, e.srv, e.tok, "POST", base+"/record", RecordBatch{Number: 1, Events: []json.RawMessage{b}}, nil); code != 200 {
			t.Fatalf("a batch with its steps: %d, want it stored", code)
		}
		return id
	}
	stored := func(id string) event.Event {
		t.Helper()
		if e, ok := storedByID(t, e.st, id); ok {
			return e
		}
		t.Fatalf("event %s is not stored", id)
		return event.Event{}
	}
	for name, steps := range badSteps() {
		for _, kind := range []event.Kind{event.RunStarted, event.ModelRequested} {
			if got := stored(post(kind, steps)); got.Steps != nil || got.Kind != kind {
				t.Errorf("%s on %s: stored %+v, want the event without steps", name, kind, got.Steps)
			}
		}
	}
	// Steps on a kind that carries none are left out too.
	if got := stored(post(event.ModelResponded, []event.TurnStep{{Step: event.StepHistory, MS: 5}})); got.Steps != nil {
		t.Errorf("steps on model.responded: stored %+v, want none", got.Steps)
	}
	good := []event.TurnStep{{Step: event.StepWait, MS: 3}, {Step: "network_wait", MS: 70}, {Step: event.StepHistory, MS: 29000, Reads: 118, Bytes: 70_000_000}}
	if got := stored(post(event.RunStarted, good)); fmt.Sprint(got.Steps) != fmt.Sprint(good) {
		t.Errorf("steps that pass, one of a word this control does not know: stored %+v, want %+v", got.Steps, good)
	}
}

// Steps of a failed setup that fail the same check are left out of its
// turn.ended; the turn still ends, failed, with its reason.
func TestControlChecksTheStepsOfAFinish(t *testing.T) {
	cases := badSteps()
	cases["a word this control does not know"] = []event.TurnStep{{Step: "network_wait", MS: 70}}
	for name, steps := range cases {
		t.Run(name, func(t *testing.T) {
			e := newOutcomeEnv(t)
			if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", AgentID: "a_0123456789abcdef", AgentBox: "none", Prompt: "x"}, queue.Links{}); err != nil {
				t.Fatal(err)
			}
			j, base := e.take(t, queue.KindTurn)
			if code := e.finish(t, base, queue.Failed, queue.ReasonSetup, queue.Result{Refused: "no", Status: 503, Steps: steps}); code != 200 {
				t.Fatalf("finish: %d", code)
			}
			var ended event.Event
			testwait.Until(t, "the turn's turn.ended", func() bool {
				var ok bool
				ended, ok = storedByID(t, e.st, endedID(j.ID))
				return ok
			})
			evs := []event.Event{ended}
			if ended.State != queue.TurnFailed {
				t.Fatalf("turn.ended: %+v", ended)
			}
			want := []event.TurnStep(nil)
			if name == "a word this control does not know" {
				want = steps
			}
			if got := evs[0].Steps; fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("turn.ended steps %+v, want %+v", got, want)
			}
		})
	}
}

// storedByID is the event of st with id, of the kinds that carry steps.
func storedByID(t *testing.T, st *store.Store, id string) (event.Event, bool) {
	t.Helper()
	for _, kind := range []event.Kind{event.RunStarted, event.ModelRequested, event.ModelResponded, event.TurnEnded} {
		evs, err := st.WholeEvents(kind, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range evs {
			if e.ID == id {
				return e, true
			}
		}
	}
	return event.Event{}, false
}
