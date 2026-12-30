package store

import (
	"fmt"
	"testing"
	"time"

	"github.com/staysup/agentbus/cost"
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

// A session can lose every reply of a range, so that Costs has no turn of it to
// mark. CostsLost names it for each range the loss may be of: one that ended
// after the session began, and began before the report.
func TestCostsLostNamesASessionWithNoReplyLeft(t *testing.T) {
	s := newStore(t)
	hour := func(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }
	at := func(e event.Event, h int) event.Event { e.Time = hour(h); return e }
	drop := ev(event.EventsDropped, "")
	drop.Dropped, drop.Sessions = 2, []string{"s1"}
	mustAppend(t, s, at(inTurn(event.RunStarted, "s1", "t1"), 1))
	mustAppend(t, s, at(started("s1", "t1", "go"), 1))
	mustAppend(t, s, at(turnCost("s2", "t2", 1, true), 1))
	mustAppend(t, s, at(drop, 3))
	named := s.Last()
	every := ev(event.EventsDropped, "")
	every.ID, every.Dropped, every.AllSessions = "every", 300, true
	mustAppend(t, s, at(every, 9))
	for _, c := range []struct {
		what string
		q    CostQuery
		want string
	}{
		{"all of the record", CostQuery{At: named}, "false [s1]"},
		{"before the drop was stored", CostQuery{At: named - 1}, "false []"},
		{"the range of the session's turn", CostQuery{At: named, To: hour(2)}, "false [s1]"},
		{"the range of the report", CostQuery{At: named, From: hour(2), To: hour(4)}, "false [s1]"},
		{"a range that ended before the session began", CostQuery{At: named, To: hour(1)}, "false []"},
		{"a range between the two", CostQuery{At: named, From: hour(2), To: hour(3)}, "false [s1]"},
		{"a range after the report", CostQuery{At: named, From: hour(4)}, "false []"},
		{"a report of every session", CostQuery{At: s.Last(), From: hour(4)}, "true []"},
	} {
		all, sessions, err := s.CostsLost(c.q)
		if got := fmt.Sprint(all, sessions); err != nil || got != c.want {
			t.Errorf("%s: %s %v, want %s", c.what, got, err, c.want)
		}
	}
}

// A session seen only through the gateway can lose its first calls and keep a
// later one, so its first event does not say when it began: every range from
// before the report may lack some of its cost.
func TestCostsLostDoesNotTrustAGatewaySessionsFirstEvent(t *testing.T) {
	hour := func(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }
	at := func(e event.Event, h int) event.Event { e.Time = hour(h); return e }
	for _, c := range []struct {
		what  string
		first []event.Event
		want  string
	}{
		{"a reply first", []event.Event{at(turnCost("s1", "", 1, true), 3)}, "false [s1]"},
		{"a rename before the reply", []event.Event{at(ev(event.SessionRenamed, "s1"), 2), at(turnCost("s1", "", 1, true), 3)}, "false [s1]"},
		{"a turn an older gateway read from a call", []event.Event{at(started("s1", "t1", "go"), 2), at(turnCost("s1", "t1", 1, true), 3)}, "false [s1]"},
		{"no event of its own", nil, "false [s1]"},
		{"a session AgentBus made", []event.Event{at(ev(event.SessionCreated, "s1"), 2), at(turnCost("s1", "", 1, true), 3)}, "false []"},
		{"a run", []event.Event{at(inTurn(event.RunStarted, "s1", "t1"), 2), at(started("s1", "t1", "go"), 3)}, "false []"},
	} {
		t.Run(c.what, func(t *testing.T) {
			s := newStore(t)
			for _, e := range c.first {
				mustAppend(t, s, e)
			}
			drop := ev(event.EventsDropped, "")
			drop.Dropped, drop.Sessions = 2, []string{"s1"}
			mustAppend(t, s, at(drop, 5))
			all, sessions, err := s.CostsLost(CostQuery{At: s.Last(), To: hour(1)})
			if got := fmt.Sprint(all, sessions); err != nil || got != c.want {
				t.Errorf("a range that ended before its first event: %s %v, want %s", got, err, c.want)
			}
		})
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

// Store.Costs sums decimal cost_usd values without SQLite floating-point drift,
// including multi-class calls stamped by cost.Default().Stamp while keeping
// sub-cent totals intact and grouping unpriced calls by model and reason.
func TestCostsDecimalSumAndStampedCalls(t *testing.T) {
	s := newStore(t)
	appendReply := func(turn string, usd float64) {
		mustAppend(t, s, turnCost("s1", turn, usd, true))
	}

	const want = 0.80
	appendReply("t-70-10", 0.70)
	appendReply("t-70-10", 0.10)
	appendReply("t-40-40", 0.40)
	appendReply("t-40-40", 0.40)

	// Every two-call cent split summing to $0.80 must match exact 0.80.
	for cents := 1; cents <= 79; cents++ {
		tid := fmt.Sprintf("pair-%d", cents)
		appendReply(tid, float64(cents)/100)
		appendReply(tid, float64(80-cents)/100)
	}

	// Sub-cent totals stay strictly below 0.80.
	appendReply("t-sub-under", 0.7999)
	appendReply("t-sub-under", 0.00005)
	appendReply("t-sub-exact", 0.7999)
	appendReply("t-sub-exact", 0.0001)

	// Producer-to-store regression (#666): two stamped Sonnet calls ($0.30 + $0.50).
	table := cost.Default()
	stamp := func(u *event.Usage) {
		e := ev(event.ModelResponded, "s1")
		e.Vendor = string(cost.Anthropic)
		e.Model = "claude-sonnet-5-5"
		e.Turn = "t-stamped"
		e.Usage = u
		table.Stamp(&e)
		mustAppend(t, s, e)
	}
	stamp(&event.Usage{InputTokens: 50_000, OutputTokens: 20_000, ServiceTier: "standard"})
	stamp(&event.Usage{InputTokens: 50_000, OutputTokens: 35_000, CacheWriteTokens: 20_000, CacheWrite5mTokens: 20_000, ServiceTier: "standard"})

	// Repeated unpriced calls in one turn merge into one NotCounted entry.
	for range 2 {
		noPrice := turnCost("s1", "t-missing", 0, false)
		noPrice.Model = "unknown-model"
		noPrice.CostUSD = nil
		mustAppend(t, s, noPrice)
	}

	got := costsBy(t, s, CostQuery{})
	if got["t-70-10"].USD != want || got["t-40-40"].USD != want || got["t-stamped"].USD != want {
		t.Fatalf("70+10=%.17g, 40+40=%.17g, stamped=%.17g; want %.17g",
			got["t-70-10"].USD, got["t-40-40"].USD, got["t-stamped"].USD, want)
	}
	for cents := 1; cents <= 79; cents++ {
		tid := fmt.Sprintf("pair-%d", cents)
		if got[tid].USD != want {
			t.Fatalf("%s: got %.17g, want %.17g", tid, got[tid].USD, want)
		}
	}
	if !(got["t-sub-under"].USD < want) || got["t-sub-exact"].USD != want {
		t.Fatalf("sub-cent under=%.17g exact=%.17g, want < %.17g and == %.17g",
			got["t-sub-under"].USD, got["t-sub-exact"].USD, want, want)
	}
	if miss := got["t-missing"]; len(miss.NotCounted) != 1 || miss.NotCounted[0].Calls != 2 || miss.NotCounted[0].Model != "unknown-model" {
		t.Fatalf("NotCounted grouping = %+v, want 1 entry with Calls=2", miss.NotCounted)
	}
}
