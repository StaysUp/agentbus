package queue

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// turnLimit is a policy reader for the tests: the seconds it holds now.
func turnLimit(s *int64) TurnLimitReader { return func() (int64, error) { return *s, nil } }

// A turn an agent's token asked for is made with the policy's time limit; the
// person's own turn with none; a limit the caller set is kept; 0 is off; a
// retry of the request after the policy changed still finds its job (#487).
func TestTurnLimitOfAskedWork(t *testing.T) {
	q, _ := open(t)
	limit := int64(180 * 60)
	q.ReadTurnLimitWith(turnLimit(&limit))
	parent := job(t, q, "")
	if parent.Spec.TimeLimit != 0 {
		t.Fatalf("the person's turn has time limit %d, want none", parent.Spec.TimeLimit)
	}
	links := asked(parent.Session, parent.Turn, parent.Session, 1)
	child, err := askTurn(q, links, "k-ask")
	if err != nil {
		t.Fatal(err)
	}
	if child.Spec.TimeLimit != 180*60 {
		t.Fatalf("asked work has time limit %d, want %d", child.Spec.TimeLimit, 180*60)
	}
	// The policy changes; the same request again is the same turn, not a
	// conflict, and keeps the limit it was made with.
	limit = 60
	again, err := askTurn(q, links, "k-ask")
	if err != nil || again.ID != child.ID || again.Spec.TimeLimit != 180*60 {
		t.Fatalf("retry of the ask: %v %s (want %s) limit %d", err, again.ID, child.ID, again.Spec.TimeLimit)
	}
	// A limit the caller set wins, above the policy's too.
	own, _, err := q.CreateTurnLinked(DefaultTeam, "", Spec{Harness: "claude", Folder: "/x", Isolate: true, Prompt: "hi", TimeLimit: 240 * 60}, links, testLimits, nil)
	if err != nil || own.Spec.TimeLimit != 240*60 {
		t.Fatalf("asked work with its own limit: %v %d, want %d", err, own.Spec.TimeLimit, 240*60)
	}
	// 0 is off.
	limit = 0
	off, err := askTurn(q, links, "")
	if err != nil || off.Spec.TimeLimit != 0 {
		t.Fatalf("asked work with the limit off: %v %d", err, off.Spec.TimeLimit)
	}
	// A policy that cannot be read makes no turn.
	q.ReadTurnLimitWith(func() (int64, error) { return 0, errors.New("no policy") })
	if _, err := askTurn(q, links, ""); err == nil {
		t.Fatal("asked work was made with a policy that cannot be read")
	}
	if _, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}, Links{}); err != nil {
		t.Fatalf("the person's turn needs no policy: %v", err)
	}
}

// A result an on delivers is a turn AgentBus started, so it gets the limit,
// even into the person's own session; a retry of a turn whose vendor could
// not be reached keeps the limit of the turn it continues.
func TestTurnLimitOfDeliveryAndRetry(t *testing.T) {
	q, c := open(t)
	limit := int64(180 * 60)
	q.ReadTurnLimitWith(turnLimit(&limit))
	q.ReadRetryLimitsWith(func() (Limits, error) { return Limits{}, nil })
	q.SetRetry(RetryPolicy{First: time.Second, Most: time.Second, Tries: 1})
	r := runner(t, q, 5)
	parent := job(t, q, "")
	_, pa := take(t, q, r)
	if _, _, err := q.Start(r.ID, pa.ID, pa.Number, lease); err != nil {
		t.Fatal(err)
	}
	links := asked(parent.Session, parent.Turn, parent.Session, 1)
	child, err := askTurn(q, links, "")
	if err != nil {
		t.Fatal(err)
	}
	onFor(t, q, child, links)
	cj, ca := take(t, q, r)
	if cj.ID != child.ID {
		t.Fatalf("took %s, want the child", cj.ID)
	}
	if _, _, err := q.Start(r.ID, ca.ID, ca.Number, lease); err != nil {
		t.Fatal(err)
	}
	// The person's turn ends, so the asker waits on nothing.
	if _, err := q.End(r.ID, pa.ID, pa.Number, Finish{Status: Finished, Session: parent.Session,
		Workspace: &Workspace{Kind: WorkspaceFolder, FolderRef: "fld_0123456789abcdef"}}); err != nil {
		t.Fatal(err)
	}
	// The child fails, its vendor unreached: the turn that continues it keeps
	// the limit it was made with, whatever the policy says now.
	limit = 60
	if _, err := q.End(r.ID, ca.ID, ca.Number, Finish{Status: Failed, Reason: ReasonAgent, Unreached: true,
		Session: child.Session, Workspace: &Workspace{Kind: WorkspaceCopy}, Result: json.RawMessage(`{"session":"` + child.Session + `"}`)}); err != nil {
		t.Fatal(err)
	}
	all, err := q.List(DefaultTeam, Filter{Session: child.Session}, 10)
	if err != nil {
		t.Fatal(err)
	}
	var retry *Job
	for i := range all {
		if all[i].Links.Retry != nil {
			retry = &all[i]
		}
	}
	if retry == nil || retry.Spec.TimeLimit != 180*60 {
		t.Fatalf("the retry: %+v, want time limit %d", retry, 180*60)
	}
	// The retry runs once its wait is over, and ends; its result is
	// delivered into the person's session.
	limit = 90 * 60
	c.add(time.Second)
	rj, ra := take(t, q, r)
	if rj.ID != retry.ID {
		t.Fatalf("took %s, want the retry", rj.ID)
	}
	if _, _, err := q.Start(r.ID, ra.ID, ra.Number, lease); err != nil {
		t.Fatal(err)
	}
	if _, err := q.End(r.ID, ra.ID, ra.Number, Finish{Status: Finished, Result: json.RawMessage(`{"session":"` + child.Session + `","state":"finished"}`)}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := q.FireOns(DefaultTeam, jobEnded(q), nil, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	ds := deliveriesOf(t, q, parent.Session)
	if len(ds) != 1 || ds[0].Spec.TimeLimit != 90*60 {
		t.Fatalf("deliveries %+v, want one with time limit %d", ds, 90*60)
	}
}

// A delivered result of a turn its time limit ended says so, with the limit.
func TestResultPromptOfATimeout(t *testing.T) {
	p := ResultPrompt(Job{Kind: KindTurn, Turn: "t_1", State: Failed, Reason: ReasonTimeout, Spec: Spec{TimeLimit: 180 * 60},
		Result: json.RawMessage(`{"session":"s","timed_out":true}`)}, nil, "", 0, nil, nil)
	if !strings.Contains(p, "Turn: t_1, failed (it ran past its time limit of 180 minutes and was stopped)") {
		t.Errorf("result prompt of a timeout:\n%s", p)
	}
	for limit, want := range map[int64]string{0: "its time limit and", 60: "of 1 minute and", 90: "of 90 seconds and"} {
		if got := TimedOutWhy(limit); !strings.Contains(got, want) {
			t.Errorf("TimedOutWhy(%d) = %q, want %q in it", limit, got, want)
		}
	}
}
