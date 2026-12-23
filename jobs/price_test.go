package jobs

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/staysup/agentbus/cost"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/store"
)

// Every call is priced at API prices (his ruling, 2026-12-10, 0.6.16
// recording): a call on the tool's own login (a subscription) too, which is
// not special-cased, by control's table, never by the cost the runner sent.
// A call whose model has no price is recorded with no cost, and every total
// it is in reads unknown, never $0: the turn's and the session's alone with
// it, and incomplete beside a known one.
func TestEveryCallPricedAndUnknownNeverZero(t *testing.T) {
	w := newOwnWorld(t, true)
	j := w.job
	own := func(id, model string, forged float64) json.RawMessage {
		b, _ := json.Marshal(event.Event{ID: id, Kind: event.ModelResponded, Time: time.Now().UTC(), Session: j.Session, Turn: j.Turn,
			Exchange: "x-" + id, Vendor: "anthropic", Model: model, Status: 200, CostUSD: &forged,
			Usage: &event.Usage{InputTokens: 1000, OutputTokens: 500, ServiceTier: "standard"}})
		return b
	}
	start, _ := json.Marshal(event.Event{ID: "e-start", Kind: event.TurnStarted, Time: time.Now().UTC(), Session: j.Session, Turn: j.Turn})
	// First only a call of a model no table prices; the runner says $0.
	if code, _ := w.record(t, RecordBatch{Events: []json.RawMessage{start, own("e-unpriced", "claude-not-a-model-1", 0)}}); code != 200 {
		t.Fatalf("record: %d", code)
	}
	unknown := func(what string, usd *float64, complete bool) {
		t.Helper()
		if usd != nil || complete {
			t.Errorf("%s: cost %v complete %v, want unknown (null), never $0", what, deref(usd), complete)
		}
	}
	ev, ok, err := w.st.EventByID(j.Session, j.Turn, "e-unpriced")
	if err != nil || !ok {
		t.Fatalf("the unpriced call: %v %v", ok, err)
	}
	unknown("the unpriced call", ev.CostUSD, ev.CostComplete != nil && *ev.CostComplete)
	turn := func() store.Turn {
		t.Helper()
		l, err := w.st.Turns(store.TurnQuery{Session: j.Session, Limit: 10})
		if err != nil || len(l.Turns) != 1 {
			t.Fatalf("turns: %+v %v", l, err)
		}
		return l.Turns[0]
	}
	session := func() store.Session {
		t.Helper()
		snap, err := w.st.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range snap.Sessions {
			if s.ID == j.Session {
				return s
			}
		}
		t.Fatalf("no session %s", j.Session)
		return store.Session{}
	}
	tu := turn()
	unknown("the turn's total", tu.CostUSD, tu.CostComplete)
	se := session()
	unknown("the session's total", se.CostUSD, se.CostComplete)

	// Then a call of a priced model on the same own login: its API price,
	// whatever the runner said.
	if code, _ := w.record(t, RecordBatch{Events: []json.RawMessage{own("e-priced", "claude-opus-5-5", 999)}}); code != 200 {
		t.Fatalf("record: %d", code)
	}
	ev, ok, err = w.st.EventByID(j.Session, j.Turn, "e-priced")
	if err != nil || !ok {
		t.Fatalf("the priced call: %v %v", ok, err)
	}
	r := cost.Default().Event(ev)
	if !r.Complete || r.USD <= 0 {
		t.Fatalf("the table prices claude-opus-5-5 at %+v", r)
	}
	if ev.CostUSD == nil || math.Abs(*ev.CostUSD-r.USD) > 1e-12 || ev.CostComplete == nil || !*ev.CostComplete {
		t.Fatalf("the subscription call costs %v complete %v, want its API price %v", deref(ev.CostUSD), ev.CostComplete, r.USD)
	}
	// A total with a known and an unknown call states the known part and
	// says it is incomplete: never a complete number.
	tu, se = turn(), session()
	for what, c := range map[string]struct {
		usd      *float64
		complete bool
	}{"the turn's total": {tu.CostUSD, tu.CostComplete}, "the session's total": {se.CostUSD, se.CostComplete}} {
		if c.usd == nil || math.Abs(*c.usd-r.USD) > 1e-12 || c.complete {
			t.Errorf("%s: %v complete %v, want %v, incomplete", what, deref(c.usd), c.complete, r.USD)
		}
	}
}

func deref(f *float64) any {
	if f == nil {
		return nil
	}
	return *f
}
