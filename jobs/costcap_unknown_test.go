package jobs

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// Issue #309, from the record to the queue: control reads a tree's cost from
// its record, and a call with no complete cost there makes the cost cap
// refuse asked work of that tree, rather than read the tree as free.
func TestCostCapReadsAnUnpricedCallAsUnknown(t *testing.T) {
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close(); st.Close() })
	if _, err := New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, Record: st}); err != nil {
		t.Fatal(err)
	}
	person, _, err := q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	f := false
	if _, ok, err := st.Append(event.Event{ID: "evt_unpriced", Kind: event.ModelResponded, Session: person.Session,
		Turn: person.Turn, Usage: &event.Usage{InputTokens: 10, OutputTokens: 60}, CostComplete: &f}); err != nil || !ok {
		t.Fatalf("record the unpriced call: %v %v", ok, err)
	}
	lim := queue.Limits{MaxCostUSD: 0.01}
	asked := queue.Links{Chain: &queue.Chain{Root: person.Session, Depth: 1, By: person.Turn, BySession: person.Session}}
	_, _, err = q.CreateTurnLinked(queue.DefaultTeam, "", queue.Spec{Harness: "claude", Folder: "/x", Prompt: "x"}, asked, lim, nil)
	var le *queue.LimitError
	if !errors.As(err, &le) || !strings.Contains(le.Msg, "not fully known") {
		t.Fatalf("asked work of a tree whose call has no price: %v, want a refusal saying the cost is not fully known", err)
	}
}

// Reviews of #315, from the record to the queue: a failed dial recorded in
// the tree (cost_complete false, no usage) does not make the cost cap refuse
// asked work of that tree; a sent response without usage, whose cost is
// unknown, still does (and so does an unpriced call that carries usage,
// TestCostCapReadsAnUnpricedCallAsUnknown).
func TestCostCapLetsAFailedDialThrough(t *testing.T) {
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close(); st.Close() })
	if _, err := New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, Record: st}); err != nil {
		t.Fatal(err)
	}
	person, _, err := q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	f := false
	if _, ok, err := st.Append(event.Event{ID: "evt_dial", Kind: event.ModelResponded, Session: person.Session,
		Turn: person.Turn, Status: 502, Error: gateway.Unreached, Unsent: true, CostComplete: &f}); err != nil || !ok {
		t.Fatalf("record the failed dial: %v %v", ok, err)
	}
	// A credential refusal control gave in the vendor's place was sent to
	// no vendor either (CodeRabbit on 45f1b9b).
	if _, ok, err := st.Append(event.Event{ID: "evt_refused", Kind: event.ModelResponded, Session: person.Session,
		Turn: person.Turn, Status: 403, Error: "control could not read its credentials", Unsent: true, CostComplete: &f}); err != nil || !ok {
		t.Fatalf("record the credential refusal: %v %v", ok, err)
	}
	lim := queue.Limits{MaxCostUSD: 0.01}
	asked := queue.Links{Chain: &queue.Chain{Root: person.Session, Depth: 1, By: person.Turn, BySession: person.Session}}
	ask := func() error {
		_, _, err := q.CreateTurnLinked(queue.DefaultTeam, "", queue.Spec{Harness: "claude", Folder: "/x", Prompt: "x"}, asked, lim, nil)
		return err
	}
	if err := ask(); err != nil {
		t.Fatalf("asked work of a tree whose calls are a failed dial and a credential refusal: %v, want it let through", err)
	}
	// A completed vendor response without usage (CodeRabbit on f3be142) was
	// sent, so its cost is unknown.
	if _, ok, err := st.Append(event.Event{ID: "evt_sent_nousage", Kind: event.ModelResponded, Session: person.Session,
		Turn: person.Turn, Status: 200, CostComplete: &f}); err != nil || !ok {
		t.Fatalf("record the sent response without usage: %v %v", ok, err)
	}
	var le *queue.LimitError
	if err := ask(); !errors.As(err, &le) || !strings.Contains(le.Msg, "not fully known") {
		t.Fatalf("asked work of a tree with a sent response without usage: %v, want a refusal saying the cost is not fully known", err)
	}
}
