package queue

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
)

// costs is a CostReader over a fixed cost per turn.
func costs(by map[string]float64) CostReader {
	return func(turns []string) (float64, error) {
		var sum float64
		for _, t := range turns {
			sum += by[t]
		}
		return sum, nil
	}
}

// Every turn job records its request tree when it is made: the person's own
// turn roots its session's, asked work is in its chain's root, whatever
// session it runs in.
func TestTurnRecordsItsTree(t *testing.T) {
	q, _ := open(t)
	parent := job(t, q, "")
	if parent.Tree != parent.Session {
		t.Fatalf("the person's turn is in tree %q, want its session %s", parent.Tree, parent.Session)
	}
	other := job(t, q, "")
	// An asked turn that continues another session belongs to the asker's
	// tree; that session's own turn stays in its own.
	cont, _, err := q.CreateTurnLinked(DefaultTeam, "", Spec{Session: ids.SessionID(other.Session), Prompt: "go on"},
		asked(parent.Session, parent.Turn, parent.Session, 1), testLimits, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cont.Tree != parent.Session || cont.Session != other.Session {
		t.Fatalf("the continuation is in tree %q, session %q; want tree %s in session %s", cont.Tree, cont.Session, parent.Session, other.Session)
	}
	if o, _ := q.Get(DefaultTeam, other.ID); o.Tree != other.Session {
		t.Fatalf("the other session's own turn moved to tree %q", o.Tree)
	}
}

// Review P2, 2026-11-25: cost was summed per session, so a turn that
// continued another session it may reach counted that session's whole earlier
// cost against its tree. Cost is summed by turn per tree now: only the tree's
// own turns count, wherever they ran.
func TestCostCountsTheTreesTurnsOnly(t *testing.T) {
	q, _ := open(t)
	parent := job(t, q, "")
	other := job(t, q, "") // another tree's session, which has cost a lot
	spent := map[string]float64{other.Turn: 5}
	q.ReadCostWith(costs(spent))
	lim := testLimits
	lim.MaxCostUSD = 1
	cont, _, err := q.CreateTurnLinked(DefaultTeam, "", Spec{Session: ids.SessionID(other.Session), Prompt: "go on"},
		asked(parent.Session, parent.Turn, parent.Session, 1), lim, nil)
	if err != nil {
		t.Fatalf("continuing a session another tree spent in: %v, want allowed", err)
	}
	// The continuation's own cost counts against the asker's tree, though it
	// ran in the other session.
	spent[cont.Turn] = 0.6
	spent[parent.Turn] = 0.4
	_, _, err = q.CreateTurnLinked(DefaultTeam, "", Spec{Harness: "claude", Folder: "/x", Prompt: "more"},
		asked(parent.Session, parent.Turn, parent.Session, 1), lim, nil)
	if !isLimit(err, "$1.00") || !strings.Contains(err.Error(), "$1.00 in all") {
		t.Fatalf("past the cost cap: %v, want the cost cap", err)
	}
	// The person's own turn is held to no cap.
	if _, _, err := q.CreateTurnLinked(DefaultTeam, "", Spec{Session: ids.SessionID(parent.Session), Prompt: "mine"}, Links{}, lim, nil); err != nil {
		t.Fatalf("the person's own turn past the cap: %v", err)
	}
}

// Review P1, 2026-11-25: a turn watching itself scheduled a continuation that
// was held to the job caps but never to the cost cap, so a tree over
// max_cost_usd_per_tree kept going. The on keeps its maker's caps, and the
// turn it delivers is made under them, in create, as every job is. Since 0.6.8
// the on watches a session (an on into the watched session is refused as a
// circle), so here it delivers the session's replies to another session.
func TestWatchHeldToTheCostCap(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 5)
	parent := job(t, q, "")
	_, pa := take(t, q, r)
	if _, _, err := q.Start(r.ID, pa.ID, pa.Number, lease); err != nil {
		t.Fatal(err)
	}
	child, err := askTurn(q, asked(parent.Session, parent.Turn, parent.Session, 1), "")
	if err != nil {
		t.Fatal(err)
	}
	_, ca := take(t, q, r)
	if _, _, err := q.Start(r.ID, ca.ID, ca.Number, lease); err != nil {
		t.Fatal(err)
	}
	lim := testLimits
	lim.MaxCostUSD = 0.25
	q.ReadCostWith(costs(map[string]float64{child.Turn: 0.30}))
	mk := Maker{Session: string(child.Session), Turn: child.Turn}
	read, last := endedRecord(t, q)
	on, err := q.RegisterWatchOn(DefaultTeam, OnTurnCompleted, OnFilter{Session: string(child.Session)}, "s_cost", "", "", mk, &lim, last())
	if err != nil {
		t.Fatal(err)
	}
	// The child's session keeps its copy, so it takes more turns.
	if _, err := q.db.Exec(`INSERT INTO copies(id, team, runner, kind, folder, created) VALUES(?,?,?,?,?,0)`,
		"ws_"+child.Session, DefaultTeam, r.ID, "overlay", "/x"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.End(r.ID, ca.ID, ca.Number, Finish{Status: Finished, Result: json.RawMessage(`{"session":"` + child.Session + `","state":"finished"}`)}); err != nil {
		t.Fatal(err)
	}
	q.ReadReplyWith(func(session, turn string) (string, error) { return "again", nil })
	to := func(session string) (DeliverTo, bool, error) { return DeliverTo{Workspace: "ws_" + session}, true, nil }
	if _, err := q.FireWatchOns(DefaultTeam, read, to, nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, d := range deliveriesOf(t, q, "s_cost") {
		t.Fatalf("a tree past its cost cap got a continuation: %s", d.Turn)
	}
	var why string
	if err := q.db.QueryRow(`SELECT error FROM on_fires WHERE on_id = ?`, on.ID).Scan(&why); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(why, "may cost at most $0.25") {
		t.Fatalf("the on fired with %q, want the cost cap", why)
	}
}

// A cost cap with no way to read cost refuses, rather than read the tree as
// free.
func TestCostCapWithoutReaderRefuses(t *testing.T) {
	q, _ := open(t)
	parent := job(t, q, "")
	lim := testLimits
	lim.MaxCostUSD = 1
	if _, _, err := q.CreateTurnLinked(DefaultTeam, "", Spec{Harness: "claude", Folder: "/x", Prompt: "x"},
		asked(parent.Session, parent.Turn, parent.Session, 1), lim, nil); err == nil {
		t.Fatal("a cost cap with no cost reader let the job through")
	}
}

// #392: the cost cap was read only when asked work was made, so asks
// accepted one after another under the cap all ran, each after the one
// before had spent the tree past it. A queued ask is held to the policy's cap
// again when it is taken: one whose tree spent the cap ends failed with the
// cap's message, before it starts, and the next job is taken in its place.
// The person's own turn is held to no cap.
func TestQueuedAskPastTheCostCapEndsAtTake(t *testing.T) {
	q, c := open(t)
	r := runner(t, q, 3)
	parent := job(t, q, "")
	_, pa := take(t, q, r)
	spent := map[string]float64{parent.Turn: 0.9}
	q.ReadCostWith(costs(spent))
	lim := testLimits
	lim.MaxCostUSD = 1
	q.ReadRetryLimitsWith(func() (Limits, error) { return lim, nil })

	// $0.90 of $1.00: all three asks are accepted.
	var asks []Job
	for _, p := range []string{"a1", "a2", "a3"} {
		c.add(time.Second) // taken in the order asked
		a, _, err := q.CreateTurnLinked(DefaultTeam, "", Spec{Harness: "claude", Folder: "/x", Prompt: p},
			asked(parent.Session, parent.Turn, parent.Session, 1), lim, nil)
		if err != nil {
			t.Fatalf("ask %s under the cap: %v", p, err)
		}
		asks = append(asks, a)
	}
	if _, err := q.End(r.ID, pa.ID, pa.Number, Finish{Status: Finished}); err != nil {
		t.Fatal(err)
	}

	// a1 starts under the cap, and takes the tree to $1.40.
	if got, _ := take(t, q, r); got.ID != asks[0].ID {
		t.Fatalf("took %s (%q), want a1 %s", got.ID, got.Spec.Prompt, asks[0].ID)
	}
	spent[asks[0].Turn] = 0.5

	// The next take of the asks' places starts neither: a2 and a3 end on the
	// way, and nothing is left to take.
	if j, _, ok, _, err := q.Take(r.ID, lease, LaneDelegated); err != nil || ok {
		t.Fatalf("took %q past the cap: %v", j.Spec.Prompt, err)
	}
	for _, a := range asks[1:] {
		j := state(t, q, a.ID)
		var res Result
		if j.Result != nil {
			_ = json.Unmarshal(j.Result, &res)
		}
		if j.State != Failed || j.Reason != ReasonSetup || j.Attempt != "" ||
			!strings.Contains(res.Refused, "$1.00 in all") || !strings.Contains(res.Refused, "$1.40") || res.Status != 403 {
			t.Errorf("ask %s past the cap: state %s reason %q attempt %q result %s", j.Spec.Prompt, j.State, j.Reason, j.Attempt, j.Result)
		}
	}
	// The person's own turn is held to no cap.
	c.add(time.Second)
	mine := job(t, q, "")
	if got, _ := take(t, q, r); got.ID != mine.ID {
		t.Fatalf("took %s, want the person's own turn %s", got.ID, mine.ID)
	}
}

// A queue that cannot read the policy's caps leaves a queued ask to the check
// create made: it starts. The policy's cap at the take is read only to end a
// job; a reader that fails never stops the runner's takes (seen as a hang of
// every asked turn in a stack with no settings, in this change's first gate).
func TestQueuedAskWithoutCapsReadStarts(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 3)
	parent := job(t, q, "")
	_, pa := take(t, q, r)
	spent := map[string]float64{parent.Turn: 0.9}
	q.ReadCostWith(costs(spent))
	lim := testLimits
	lim.MaxCostUSD = 1
	a, _, err := q.CreateTurnLinked(DefaultTeam, "", Spec{Harness: "claude", Folder: "/x", Prompt: "a1"},
		asked(parent.Session, parent.Turn, parent.Session, 1), lim, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.End(r.ID, pa.ID, pa.Number, Finish{Status: Finished}); err != nil {
		t.Fatal(err)
	}
	spent[parent.Turn] = 5
	if got, _ := take(t, q, r); got.ID != a.ID {
		t.Fatalf("took %s, want the ask %s", got.ID, a.ID)
	}
	// Nor does a policy that cannot be read now stop the take.
	q.ReadRetryLimitsWith(func() (Limits, error) { return Limits{}, errors.New("no settings") })
	b, _, err := q.CreateTurnLinked(DefaultTeam, "", Spec{Harness: "claude", Folder: "/x", Prompt: "a2"},
		asked(parent.Session, parent.Turn, parent.Session, 1), Limits{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := take(t, q, r); got.ID != b.ID {
		t.Fatalf("took %s, want the ask %s", got.ID, b.ID)
	}
}
