package api

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// A turn shows when a runner took it, beside asked and started, and the
// single turn the steps of its start and of its first call (#1033), read
// from the events that carry them: an event without steps shows none.
func TestATurnShowsTakenAndItsSteps(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	at := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	n := 0
	add := func(ev event.Event, after time.Duration) {
		n++
		ev.ID, ev.Time = fmt.Sprintf("e%d", n), at.Add(after)
		appendAll(t, e.store, ev)
	}
	start := []event.TurnStep{{Step: event.StepWait, MS: 3}, {Step: event.StepHistory, MS: 29000, Reads: 118, Bytes: 70_000_000}}
	call := []event.TurnStep{{Step: event.StepHistory, MS: 26000, Reads: 4, Bytes: 9000}}
	// A turn of this release: taken, started with steps, a side call first,
	// then its first call with steps, then a later call.
	add(event.Event{Kind: event.TurnTaken, Turn: "t_new", JobSession: "s1", Runner: "con_00000000000000a1"}, 0)
	add(event.Event{Kind: event.RunStarted, Session: "s1", Turn: "t_new", Hold: "h1", Harness: "claude", Steps: start}, 29*time.Second)
	add(event.Event{Kind: event.TurnStarted, Session: "s1", Turn: "t_new", Text: "hi", Harness: "claude"}, 29*time.Second)
	add(event.Event{Kind: event.ModelRequested, Session: "s1", Turn: "t_new", Exchange: "x1", Side: true}, 30*time.Second)
	add(event.Event{Kind: event.ModelRequested, Session: "s1", Turn: "t_new", Exchange: "x2", Steps: call}, 56*time.Second)
	add(event.Event{Kind: event.ModelRequested, Session: "s1", Turn: "t_new", Exchange: "x3"}, 57*time.Second)
	// A turn an older runner ran: its events carry no steps.
	add(event.Event{Kind: event.TurnTaken, Turn: "t_old", JobSession: "s1", Runner: "con_00000000000000a1"}, 0)
	add(event.Event{Kind: event.RunStarted, Session: "s1", Turn: "t_old", Hold: "h2", Harness: "claude"}, time.Second)
	add(event.Event{Kind: event.TurnStarted, Session: "s1", Turn: "t_old", Text: "hi", Harness: "claude"}, time.Second)
	add(event.Event{Kind: event.ModelRequested, Session: "s1", Turn: "t_old", Exchange: "x4"}, 2*time.Second)

	var one OneTurn
	if code := getJSON(t, e, "/api/v0/turns/t_new?session=s1", &one); code != 200 {
		t.Fatalf("GET turn: %d", code)
	}
	if one.Turn.Taken == nil || !one.Turn.Taken.Equal(at) {
		t.Errorf("taken %v, want %v", one.Turn.Taken, at)
	}
	if fmt.Sprint(one.Turn.StartSteps) != fmt.Sprint(start) || fmt.Sprint(one.Turn.CallSteps) != fmt.Sprint(call) {
		t.Errorf("start_steps %+v and call_steps %+v, want %+v and %+v", one.Turn.StartSteps, one.Turn.CallSteps, start, call)
	}
	// The list shows taken, and no steps: it carries facts of every turn.
	var list TurnList
	if code := getJSON(t, e, "/api/v0/turns?session=s1", &list); code != 200 {
		t.Fatalf("GET turns: %d", code)
	}
	var ids []string
	for _, row := range list.Turns {
		ids = append(ids, row.ID)
		if row.Taken == nil || row.StartSteps != nil || row.CallSteps != nil {
			t.Errorf("turn %s in the list: taken %v, steps %+v %+v; want taken and no steps", row.ID, row.Taken, row.StartSteps, row.CallSteps)
		}
	}
	if slices.Sort(ids); !slices.Equal(ids, []string{"t_new", "t_old"}) {
		t.Errorf("the list has the turns %v, want t_new and t_old once each", ids)
	}
	// The older runner's turn: taken, and no steps at all, as absent.
	resp, b := do(t, e.req(t, "GET", "/api/v0/turns/t_old?session=s1", nil))
	if resp.StatusCode != 200 || !strings.Contains(b, `"taken":`) || strings.Contains(b, "steps") {
		t.Errorf("a turn without steps: %d %s", resp.StatusCode, b)
	}
}

// A turn that did not start shows the steps its runner went through before
// it stopped, from its turn.ended, which control copied from the runner's
// finish.
func TestATurnThatDidNotStartShowsItsSteps(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	j, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Prompt: "p", Scratch: "s_x", Session: "s_x", Workspace: "s_x"}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	steps := []event.TurnStep{{Step: event.StepHistory, MS: 61000, Reads: 7, Bytes: 700}}
	appendAll(t, e.store,
		event.Event{ID: "tt", Kind: event.TurnTaken, Turn: j.Turn, JobSession: j.Session, Runner: "con_00000000000000a1", Time: time.Now().UTC()},
		event.Event{ID: "te", Kind: event.TurnEnded, Turn: j.Turn, JobSession: j.Session, State: "failed", Error: queue.ReasonSetup, Steps: steps, Time: time.Now().UTC()})
	var one OneTurn
	if code := getJSON(t, e, "/api/v0/turns/"+j.Turn, &one); code != 200 {
		t.Fatalf("GET turn: %d", code)
	}
	if fmt.Sprint(one.Turn.StartSteps) != fmt.Sprint(steps) || one.Turn.CallSteps != nil || one.Turn.Taken == nil {
		t.Fatalf("a turn that did not start: taken %v, start_steps %+v, call_steps %+v; want taken and %+v", one.Turn.Taken, one.Turn.StartSteps, one.Turn.CallSteps, steps)
	}
	if b, _ := json.Marshal(one.Turn); strings.Contains(string(b), `"started"`) {
		t.Fatalf("a turn that did not start reads started: %s", b)
	}
}
