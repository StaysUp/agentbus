package store

import (
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

// costsBy is Costs of q up to the store's end, by turn.
func costsBy(t *testing.T, s *Store, q CostQuery) map[string]TurnCost {
	t.Helper()
	q.At = s.Last()
	list, err := s.Costs(q)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]TurnCost{}
	for _, c := range list {
		out[c.Turn] = c
	}
	if len(out) != len(list) {
		t.Fatalf("a turn is there twice: %+v", list)
	}
	return out
}

// A record from before 0.6.14 has replies that name no agent: the turn's
// start does, and Costs reads it when asked for agents.
func TestCostsFindTheAgentOfAnOldReply(t *testing.T) {
	s := newStore(t)
	st := started("s", "old", "go")
	st.AgentID = "a_1"
	mustAppend(t, s, st)
	mustAppend(t, s, turnCost("s", "old", 1, true))
	mustAppend(t, s, turnCost("s", "nostart", 1, true))
	if _, err := s.w.Exec(`UPDATE events SET data = json_remove(data, '$.to') WHERE kind = 'model.responded'`); err != nil {
		t.Fatal(err)
	}
	if got := costsBy(t, s, CostQuery{})["old"].Agent; got != "" {
		t.Fatalf("the reply names agent %q, want none: the test holds nothing", got)
	}
	got := costsBy(t, s, CostQuery{Agents: true})
	if got["old"].Agent != "a_1" || got["nostart"].Agent != "" {
		t.Errorf("agents %+v, want a_1 for old and none for nostart", got)
	}
}

// A drop reported once a range has begun may have lost calls of it; one
// reported before it began did not. Costs stops at the seq it is given.
func TestCostsKnowWhatTheRecordLost(t *testing.T) {
	s := newStore(t)
	at := func(e event.Event, h int) event.Event { e.Time = t0.Add(time.Duration(h) * time.Hour); return e }
	mustAppend(t, s, at(turnCost("s1", "t1", 1, true), 1))
	d := ev(event.EventsDropped, "")
	d.Dropped, d.Sessions = 1, []string{"s1"}
	mustAppend(t, s, at(d, 2))
	mustAppend(t, s, at(turnCost("s1", "t2", 1, true), 3))
	mustAppend(t, s, at(turnCost("s2", "t3", 1, true), 3))
	all := costsBy(t, s, CostQuery{})
	if !all["t1"].Dropped || !all["t2"].Dropped || all["t3"].Dropped {
		t.Errorf("all: %+v, want s1's turns marked and not s2's", all)
	}
	later := costsBy(t, s, CostQuery{From: t0.Add(150 * time.Minute)})
	if len(later) != 2 || later["t2"].Dropped {
		t.Errorf("after the drop: %+v, want t2 and t3, none marked", later)
	}
	list, err := s.Costs(CostQuery{At: 1})
	if err != nil || len(list) != 1 || list[0].Turn != "t1" || list[0].Dropped {
		t.Errorf("at seq 1: %+v %v, want t1 alone, not marked", list, err)
	}
}

// A harness's checks as it starts are of no turn, and a session can have those
// of several agents and keys: each keeps its own, so none is shown as another
// agent's cost.
func TestCostsOfNoTurnStayWithTheirOwnAgent(t *testing.T) {
	s := newStore(t)
	turn := func(id, key, acting string, agent ids.AgentID) {
		e := started("s", id, "go")
		e.KeyID, e.AgentKeyID, e.AgentID = key, acting, agent
		mustAppend(t, s, e)
	}
	check := func(run string, usd float64) {
		e := turnCost("s", "", usd, true)
		e.Probe, e.Run = true, run
		mustAppend(t, s, e)
	}
	turn("t_1", "key_a", "key_1", "a_1")
	turn("t_2", "key_b", "key_9", "a_9")
	check("t_1", 1)
	check("t_2", 10)
	check("t_1", 2)
	list, err := s.Costs(CostQuery{At: s.Last()})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]TurnCost{}
	for _, c := range list {
		got[c.StartingKey+" "+c.ActingKey+" "+c.Agent] = c
	}
	one, nine := got["key_a key_1 a_1"], got["key_b key_9 a_9"]
	if len(list) != 2 || one.Calls != 2 || one.USD != 3 || nine.Calls != 1 || nine.USD != 10 {
		t.Errorf("costs of no turn: %+v, want a_1's 2 calls at 3 and a_9's 1 at 10", list)
	}
}
