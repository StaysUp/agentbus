package queue

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

// holdLimits is a $1.00 cap with a hold of hold per turn.
func holdLimits(hold float64) Limits {
	l := testLimits
	l.MaxCostUSD, l.HoldUSD = 1, hold
	return l
}

// askUnder asks for a turn of parent's tree under lim.
func askUnder(q *Queue, parent Job, prompt string, lim Limits) (Job, error) {
	j, _, err := q.CreateTurnLinked(DefaultTeam, "", Spec{Harness: "claude", Folder: "/x", Prompt: prompt},
		asked(parent.Session, parent.Turn, parent.Session, 1), lim, nil)
	return j, err
}

// #392 step 2: asks accepted at once each read what was spent, so they all
// passed on the same remainder. With a hold, each turn the cap binds holds it
// from when it is asked for: $0.20 spent and three $0.25 holds leave $0.05,
// so a fourth ask is refused, in words that name what was spent and what is
// held. Each job that ends gives its hold back, however it ends.
func TestHoldRefusesAnAskPastTheCap(t *testing.T) {
	q, c := open(t)
	r := runner(t, q, 5)
	parent := job(t, q, "")
	_, pa := take(t, q, r)
	spent := map[string]float64{parent.Turn: 0.20}
	q.ReadCostWith(costs(spent))
	lim := holdLimits(0.25)

	var asks []Job
	for _, p := range []string{"a1", "a2", "a3"} {
		c.add(time.Second)
		a, err := askUnder(q, parent, p, lim)
		if err != nil {
			t.Fatalf("ask %s under the cap: %v", p, err)
		}
		if a.HeldUSD != 0.25 {
			t.Fatalf("ask %s holds $%.2f, want $0.25", p, a.HeldUSD)
		}
		asks = append(asks, a)
	}
	_, err := askUnder(q, parent, "a4", lim)
	if !isLimit(err, "$1.00") || !strings.Contains(err.Error(), "cost $0.20") ||
		!strings.Contains(err.Error(), "hold $0.75 more") || !strings.Contains(err.Error(), "would hold $0.25") {
		t.Fatalf("a fourth ask: %v, want the cap naming $0.20 spent and $0.75 held", err)
	}

	// An ask cancelled while it waits gives its hold back.
	if _, err := q.Cancel(DefaultTeam, asks[0].ID); err != nil {
		t.Fatal(err)
	}
	a4, err := askUnder(q, parent, "a4", lim)
	if err != nil {
		t.Fatalf("an ask after one was cancelled: %v", err)
	}
	if _, err := askUnder(q, parent, "a5", lim); !isLimit(err, "$1.00") {
		t.Fatalf("a fifth ask: %v, want the cap", err)
	}

	// An ask that ran gives its hold back when it ends, and what it spent
	// counts instead.
	if _, err := q.End(r.ID, pa.ID, pa.Number, Finish{Status: Finished}); err != nil {
		t.Fatal(err)
	}
	got, ga := take(t, q, r)
	if got.ID != asks[1].ID {
		t.Fatalf("took %s (%q), want a2", got.ID, got.Spec.Prompt)
	}
	spent[got.Turn] = 0.10
	if _, err := q.End(r.ID, ga.ID, ga.Number, Finish{Status: Finished}); err != nil {
		t.Fatal(err)
	}
	// $0.30 spent, a3 and a4 hold $0.50: $0.20 is left, under a hold.
	if _, err := askUnder(q, parent, "a5", lim); !isLimit(err, "$1.00") || !strings.Contains(err.Error(), "cost $0.30") {
		t.Fatalf("an ask with $0.20 left: %v, want the cap naming $0.30 spent", err)
	}
	spent[got.Turn] = 0.05
	if _, err := askUnder(q, parent, "a5", lim); err != nil {
		t.Fatalf("an ask with $0.25 left: %v", err)
	}
	if j := state(t, q, a4.ID); j.State != Queued {
		t.Fatalf("a4 is %s, want queued", j.State)
	}
}

// A turn that has not ended counts the larger of what it spent and its hold:
// a turn past its hold counts what it spent, not both.
func TestHoldCountsTheLargerOfSpendAndHold(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 5)
	parent := job(t, q, "")
	_, pa := take(t, q, r)
	spent := map[string]float64{parent.Turn: 0.20}
	q.ReadCostWith(costs(spent))
	lim := holdLimits(0.25)
	if _, err := q.End(r.ID, pa.ID, pa.Number, Finish{Status: Finished}); err != nil {
		t.Fatal(err)
	}
	a1, err := askUnder(q, parent, "a1", lim)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := take(t, q, r); got.ID != a1.ID {
		t.Fatalf("took %s, want a1", got.ID)
	}
	// a1 runs and has spent $0.40, past its $0.25 hold: $0.60 counted.
	spent[a1.Turn] = 0.40
	if _, err := askUnder(q, parent, "a2", lim); err != nil {
		t.Fatalf("an ask at $0.85: %v", err)
	}
	if _, err := askUnder(q, parent, "a3", lim); !isLimit(err, "$1.00") || !strings.Contains(err.Error(), "cost $0.60") ||
		!strings.Contains(err.Error(), "hold $0.25 more") {
		t.Fatalf("an ask at $1.10: %v, want the cap naming $0.60 spent and $0.25 held", err)
	}
}

// Hold 0 is the rule without holds: asks pass while the tree has spent less
// than the cap, however many are waiting, and none holds anything.
func TestHoldZeroHoldsNothing(t *testing.T) {
	q, _ := open(t)
	parent := job(t, q, "")
	q.ReadCostWith(costs(map[string]float64{parent.Turn: 0.90}))
	for _, p := range []string{"a1", "a2", "a3", "a4"} {
		a, err := askUnder(q, parent, p, holdLimits(0))
		if err != nil {
			t.Fatalf("ask %s with no hold: %v", p, err)
		}
		if a.HeldUSD != 0 {
			t.Fatalf("ask %s holds $%.2f with hold 0", p, a.HeldUSD)
		}
	}
	// Nor does a hold bind with the cap off.
	off := holdLimits(0.5)
	off.MaxCostUSD = 0
	if a, err := askUnder(q, parent, "a5", off); err != nil || a.HeldUSD != 0 {
		t.Fatalf("an ask with the cap off: held $%.2f, %v", a.HeldUSD, err)
	}
}

// At the take a job's own hold counts once: a queued ask whose tree's other
// turns spent past their holds while it waited ends with the cap's message,
// where one whose tree still has room for its hold starts.
func TestHoldCountedOnceAtTake(t *testing.T) {
	q, c := open(t)
	r := runner(t, q, 5)
	parent := job(t, q, "")
	_, pa := take(t, q, r)
	spent := map[string]float64{parent.Turn: 0.20}
	q.ReadCostWith(costs(spent))
	lim := holdLimits(0.25)
	q.ReadRetryLimitsWith(func() (Limits, error) { return lim, nil })
	var asks []Job
	for _, p := range []string{"a1", "a2", "a3"} {
		c.add(time.Second)
		a, err := askUnder(q, parent, p, lim)
		if err != nil {
			t.Fatal(err)
		}
		asks = append(asks, a)
	}
	if _, err := q.End(r.ID, pa.ID, pa.Number, Finish{Status: Finished}); err != nil {
		t.Fatal(err)
	}
	// a1 runs. Within its hold, a2 still fits: $0.20 spent, three holds.
	if got, _ := take(t, q, r); got.ID != asks[0].ID {
		t.Fatalf("took %s, want a1", got.ID)
	}
	spent[asks[0].Turn] = 0.20
	if got, _ := take(t, q, r); got.ID != asks[1].ID {
		t.Fatalf("took %s, want a2", got.ID)
	}
	// a1 spends $0.50, past its hold: $0.70 spent, a1 and a2 count $0.75,
	// and a3's own $0.25 passes the cap.
	spent[asks[0].Turn] = 0.50
	if j, _, ok, _, err := q.Take(r.ID, lease, LaneDelegated); err != nil || ok {
		t.Fatalf("took %q past the cap: %v", j.Spec.Prompt, err)
	}
	j := state(t, q, asks[2].ID)
	var res Result
	if j.Result != nil {
		_ = json.Unmarshal(j.Result, &res)
	}
	if j.State != Failed || j.Reason != ReasonSetup || res.Status != 403 || !strings.Contains(res.Refused, "would hold $0.25") {
		t.Fatalf("a3 past the cap: state %s reason %q result %s", j.State, j.Reason, j.Result)
	}
}

// A turn whose vendor could not be reached is continued in the same write
// that ends it, while it still holds: the go-on turn takes over its hold, so
// the tree counts it once and a tree that held its cap exactly still goes on.
func TestGoOnTurnTakesOverTheHold(t *testing.T) {
	q, c := open(t)
	r := runner(t, q, 5)
	parent := job(t, q, "")
	_, pa := take(t, q, r)
	q.ReadCostWith(costs(map[string]float64{parent.Turn: 0.20}))
	lim := holdLimits(0.40)
	q.ReadRetryLimitsWith(func() (Limits, error) { return lim, nil })
	if _, err := q.End(r.ID, pa.ID, pa.Number, Finish{Status: Finished}); err != nil {
		t.Fatal(err)
	}
	a1, err := askUnder(q, parent, "a1", lim)
	if err != nil {
		t.Fatal(err)
	}
	c.add(time.Second)
	// $0.20 spent and two $0.40 holds: the cap, exactly.
	if _, err := askUnder(q, parent, "a2", lim); err != nil {
		t.Fatalf("an ask up to the cap: %v", err)
	}
	got, ga := take(t, q, r)
	if got.ID != a1.ID {
		t.Fatalf("took %s, want a1", got.ID)
	}
	if _, _, err := q.Start(r.ID, ga.ID, ga.Number, lease); err != nil {
		t.Fatal(err)
	}
	ended, err := q.End(r.ID, ga.ID, ga.Number, Finish{Status: Failed, Unreached: true})
	if err != nil {
		t.Fatal(err)
	}
	if ended.Reason != ReasonContinued {
		t.Fatalf("a1 ended %q, want continued: its hold counted twice", ended.Reason)
	}
	var held float64
	if err := q.db.QueryRow(`SELECT held_usd FROM jobs WHERE json_extract(links, '$.retry.of') = ?`, a1.Turn).Scan(&held); err != nil {
		t.Fatal(err)
	}
	if held != 0.40 {
		t.Fatalf("the go-on turn holds $%.2f, want a1's $0.40", held)
	}
	// It holds as a1 did: nothing more fits.
	if _, err := askUnder(q, parent, "a3", lim); !isLimit(err, "$1.00") {
		t.Fatalf("an ask past the go-on turn's hold: %v, want the cap", err)
	}
}

// The queue has one writer, so asks of one tree made at the same moment are
// checked one after another: a $1.00 cap with $0.25 holds takes four of ten,
// never more (run under -race in the gate).
func TestParallelAsksNeverBothPass(t *testing.T) {
	q, _ := open(t)
	parent := job(t, q, "")
	q.ReadCostWith(costs(map[string]float64{}))
	lim := holdLimits(0.25)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var accepted, refused int
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := askUnder(q, parent, "a", lim)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				accepted++
			case isLimit(err, "$1.00"):
				refused++
			default:
				t.Errorf("ask: %v", err)
			}
		}()
	}
	wg.Wait()
	if accepted != 4 || refused != 6 {
		t.Fatalf("%d asks accepted and %d refused, want 4 and 6", accepted, refused)
	}
}
