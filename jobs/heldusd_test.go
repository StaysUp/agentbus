package jobs

import (
	"encoding/json"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// What a turn holds against its tree's cost cap is on its turn.started, from
// the turn's job (queue/budget.go), whatever the runner sent: an asked turn
// holds the hold it was asked with, the person's own turn holds nothing.
func TestTurnStartedNamesItsHold(t *testing.T) {
	e := newOutcomeEnv(t)
	parent, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Folder: "/x", Prompt: "mine"}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	pj, pbase := e.take(t, queue.KindTurn)
	if pj.ID != parent.ID {
		t.Fatalf("took %s, want the person's turn %s", pj.ID, parent.ID)
	}
	start := func(j queue.Job, base string) float64 {
		t.Helper()
		b, _ := json.Marshal(event.Event{ID: "e-start-" + j.Turn, Kind: event.TurnStarted, Session: j.Session, Turn: j.Turn, HeldUSD: 9})
		if code := send(t, e.srv, e.tok, "POST", base+"/record", RecordBatch{Number: 1, Events: []json.RawMessage{b}}, nil); code != 200 {
			t.Fatalf("record: %d", code)
		}
		ev, ok, err := e.st.EventByID(j.Session, j.Turn, "e-start-"+j.Turn)
		if err != nil || !ok {
			t.Fatalf("turn.started: %v %v", ok, err)
		}
		return ev.HeldUSD
	}
	if got := start(pj, pbase); got != 0 {
		t.Errorf("the person's own turn holds $%.2f, want nothing", got)
	}
	links := queue.Links{Chain: &queue.Chain{Root: pj.Session, Depth: 1, By: pj.Turn, BySession: pj.Session}}
	if _, _, err := e.q.CreateTurnLinked(queue.DefaultTeam, "", queue.Spec{Harness: "claude", Folder: "/x", Prompt: "asked"}, links,
		queue.Limits{MaxCostUSD: 1, HoldUSD: 0.25}, nil); err != nil {
		t.Fatal(err)
	}
	// Asked work takes a delegated place, not the interactive one e.take
	// asks for: the machine gets one (atonce.go).
	rs, err := e.q.Runners(queue.DefaultTeam)
	if err != nil || len(rs) != 1 {
		t.Fatalf("runners: %d %v", len(rs), err)
	}
	one := 1
	if _, err := e.q.SetTurnsAtOnce(queue.DefaultTeam, rs[0].ID, &one); err != nil {
		t.Fatal(err)
	}
	var taken TakenWork
	if code := send(t, e.srv, e.tok, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: queue.LaneDelegated}, &taken); code != 200 || taken.Job == nil {
		t.Fatalf("take the asked turn: %d", code)
	}
	aj, abase := *taken.Job, "/api/v0/runner/attempts/"+taken.Attempt.ID
	if code := send(t, e.srv, e.tok, "POST", abase+"/start", AttemptCall{Number: 1}, nil); code != 200 {
		t.Fatalf("start: %d", code)
	}
	if got := start(aj, abase); got != 0.25 {
		t.Errorf("the asked turn holds $%.2f, want its job's $0.25", got)
	}
}
