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
	for _, kind := range []event.Kind{event.RunStarted, event.ModelRequested, event.ModelResponded, event.TurnEnded, event.TurnStarted, event.ContextAdded} {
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

// The check of a runner's steps touches nothing else of an event: a
// context.added, turn.started and run.started with main's fields, sent with
// steps that fail, are stored with every field as sent and no steps.
func TestTheStepsCheckLeavesTheRestOfAnEvent(t *testing.T) {
	e := newOutcomeEnv(t)
	if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", AgentID: "a_0123456789abcdef", AgentBox: "none", Prompt: "x"}, queue.Links{}); err != nil {
		t.Fatal(err)
	}
	j, base := e.take(t, queue.KindTurn)
	at := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	full := map[event.Kind]event.Event{
		event.ContextAdded: {Added: []event.Added{{Kind: event.AddedAgentsMD, Bytes: 5, Text: "rules"}, {Kind: event.AddedInstructions, Bytes: 4, Text: "role"},
			{Kind: event.AddedMCPInstructions, Bytes: 3, Text: "mcp"}}},
		event.TurnStarted: {Text: "hi", Harness: "claude", Continuity: "replay", ReplayFrom: "t_0", Context: "earlier", Unkept: []string{"rules"},
			Model: "claude-x", HistoryBudget: 0.5, CommandsRun: true, SettingsVersion: 3, RulesVersion: "rv"},
		event.RunStarted: {Harness: "claude", Model: "claude-x", Continuity: "replay", OwnLogin: true, HomeWritten: []string{"CLAUDE.md", "skills/a/SKILL.md"},
			HomeKept: []string{".claude/CLAUDE.md.kept"}},
	}
	bad := []event.TurnStep{{Step: "history read from /home/ann", MS: -1}}
	for kind, ev := range full {
		ev.ID, ev.Kind, ev.Time, ev.Session, ev.Turn = "evt_keep_"+string(kind), kind, at, j.Session, j.Turn
		sent, _ := json.Marshal(ev)
		ev.Steps = bad
		b, _ := json.Marshal(ev)
		if code := send(t, e.srv, e.tok, "POST", base+"/record", RecordBatch{Number: 1, Events: []json.RawMessage{b}}, nil); code != 200 {
			t.Fatalf("%s: %d, want it stored", kind, code)
		}
		got, ok := storedByID(t, e.st, ev.ID)
		if !ok {
			t.Fatalf("%s is not stored", kind)
		}
		if got.Steps != nil {
			t.Errorf("%s: stored steps %+v, want none", kind, got.Steps)
		}
		stored, _ := json.Marshal(got)
		var want, have map[string]json.RawMessage
		json.Unmarshal(sent, &want)
		json.Unmarshal(stored, &have)
		for k, v := range want {
			if string(have[k]) != string(v) {
				t.Errorf("%s: %s stored %s, want %s as sent", kind, k, have[k], v)
			}
		}
	}
}

// The steps a runner names on a call through the relay pass the same check as
// any it sends: a step that fails it is left out with a line in the log, and
// the call is recorded. They are on no other field of the record.
func TestTheRelayChecksARunnersSteps(t *testing.T) {
	for v, want := range map[string][]event.TurnStep{
		"history,history_ms=29000,history_reads=3,history_bytes=900": {{Step: event.StepHistory, MS: 29000, Reads: 3, Bytes: 900}},
		"history,history_ms=5,history_bytes=900":                     nil, // bytes with no read
		"history,home_ms=5":                                          nil,
	} {
		var logged []string
		s := &Server{Logf: func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }}
		got := s.relayedSteps(v, "t_1")
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%q: steps %+v, want %+v", v, got, want)
		}
		if left := strings.Contains(v, "history_bytes") && want == nil; left != (len(logged) == 1) {
			t.Errorf("%q: logged %q", v, logged)
		}
	}
}
