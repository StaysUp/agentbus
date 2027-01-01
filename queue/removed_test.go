package queue

import (
	"errors"
	"strings"
	"testing"

	"github.com/staysup/agentbus/ids"
)

// A session whose runner was removed takes no more work: its queued turn
// ends at the removal with a reason naming the machine, and a new turn of
// it is refused with the same reason (0.5.1).
func TestRemovedRunnerEndsItsSessionsWork(t *testing.T) {
	q, c := open(t)
	r, err := q.RegisterRunner(DefaultTeam, "studio mac", nil, HashToken(NewID("tok_")), &Capabilities{Wall: testWall(), Machine: conA})
	if err != nil {
		t.Fatal(err)
	}
	other := capsRunner(t, q, nil, nil)
	first := makeJob(t, q, Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", FolderRef: refX, Machine: conA})
	j, a, ok, err := q.Take(r.ID, lease, LaneInteractive)
	if err != nil || !ok || j.ID != first.ID {
		t.Fatalf("take: %v %v", ok, err)
	}
	if _, _, err := q.Start(r.ID, a.ID, 1, lease); err != nil {
		t.Fatal(err)
	}
	if _, err := q.End(r.ID, a.ID, 1, Finish{Status: Finished, Session: j.Session, Result: []byte(`{"changeset":"` + hexOf('1') + `"}`),
		Workspace: ranIn(j)}); err != nil {
		t.Fatal(err)
	}
	next := makeJob(t, q, Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Session: ids.SessionID(first.Session)})
	c.add(2 * RunnerFresh) // the runner went offline; the other one is seen again
	if _, _, ok, err := q.Take(other.ID, lease, LaneInteractive); err != nil || ok {
		t.Fatalf("the other runner took a job: %v %v", ok, err)
	}
	if err := q.RemoveRunner(DefaultTeam, r.MachineID()); err != nil {
		t.Fatal(err)
	}
	why := RunnerRemovedWhy("studio mac")
	if !strings.Contains(why, `"studio mac"`) {
		t.Fatalf("the reason does not name the machine: %q", why)
	}
	got, err := q.Get(DefaultTeam, next.ID)
	if err != nil || got.State != Failed || got.Ended == nil || got.Reason != ReasonSetup {
		t.Fatalf("the queued turn: %s %s %v", got.State, got.Reason, err)
	}
	if res, err := ReadResult(got.Result); err != nil || res.Refused != why || res.Status != 409 {
		t.Fatalf("the queued turn's result %s, want the reason", got.Result)
	}
	var removed *RunnerRemovedError
	if _, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Session: ids.SessionID(first.Session), Prompt: "again"}, Links{}); !errors.As(err, &removed) || err.Error() != why {
		t.Fatalf("a new turn: %v, want the reason", err)
	}
}

// Work that becomes queued after the removal ends too, at the next sweep:
// a next turn the runner had taken, whose lease runs out, and a next turn
// of a session whose first turn's saved finish ends after the removal
// (review of 2026-11-12, codex P1).
func TestRemovedRunnerEndsWorkQueuedLater(t *testing.T) {
	why := RunnerRemovedWhy("studio mac")
	ended := func(t *testing.T, q *Queue, id string) {
		t.Helper()
		got, err := q.Get(DefaultTeam, id)
		if err != nil || got.State != Failed {
			t.Fatalf("job %s is %s, %v; want it ended", id, got.State, err)
		}
		if res, _ := ReadResult(got.Result); res.Refused != why {
			t.Fatalf("job %s result %s", id, got.Result)
		}
	}
	setup := func(t *testing.T) (*Queue, *clock, Runner, Job, Attempt) {
		q, c := open(t)
		r, err := q.RegisterRunner(DefaultTeam, "studio mac", nil, HashToken(NewID("tok_")), &Capabilities{Wall: testWall(), Machine: conA})
		if err != nil {
			t.Fatal(err)
		}
		first := makeJob(t, q, Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", FolderRef: refX, Machine: conA})
		j, a, ok, err := q.Take(r.ID, lease, LaneInteractive)
		if err != nil || !ok || j.ID != first.ID {
			t.Fatalf("take: %v %v", ok, err)
		}
		if _, _, err := q.Start(r.ID, a.ID, 1, lease); err != nil {
			t.Fatal(err)
		}
		return q, c, r, j, a
	}
	fin := func(j Job) Finish {
		return Finish{Status: Finished, Session: j.Session, Result: []byte(`{"changeset":"` + hexOf('1') + `"}`),
			Workspace: ranIn(j)}
	}
	t.Run("taken, then its lease runs out", func(t *testing.T) {
		q, c, r, j, a := setup(t)
		if _, err := q.End(r.ID, a.ID, 1, fin(j)); err != nil {
			t.Fatal(err)
		}
		next := makeJob(t, q, Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Session: ids.SessionID(j.Session)})
		if got, _, ok, err := q.Take(r.ID, lease, LaneInteractive); err != nil || !ok || got.ID != next.ID {
			t.Fatalf("take next: %v %v", ok, err)
		}
		c.add(2 * RunnerFresh)
		if err := q.RemoveRunner(DefaultTeam, r.MachineID()); err != nil {
			t.Fatal(err)
		}
		if _, err := q.Sweep(); err != nil {
			t.Fatal(err)
		}
		ended(t, q, next.ID)
	})
	t.Run("the first turn's saved finish ends after the removal", func(t *testing.T) {
		q, c, r, j, a := setup(t)
		if _, _, err := q.Accept(r.ID, a.ID, 1, fin(j)); err != nil {
			t.Fatal(err)
		}
		next := makeJob(t, q, Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Session: ids.SessionID(j.Session)})
		c.add(2 * RunnerFresh)
		if err := q.RemoveRunner(DefaultTeam, r.MachineID()); err != nil {
			t.Fatal(err)
		}
		if _, err := q.End(r.ID, a.ID, 1, fin(j)); err != nil {
			t.Fatal(err)
		}
		if _, err := q.Sweep(); err != nil {
			t.Fatal(err)
		}
		ended(t, q, next.ID)
	})
}

// A removal still queued when its machine is removed ends with the reason, and is
// marked due for its files.removed: no runner will do it, so the record is where
// it is read.
func TestRemovedRunnerMarksQueuedRemovalDue(t *testing.T) {
	q, c := open(t)
	r, err := q.RegisterRunner(DefaultTeam, "studio mac", nil, HashToken(NewID("tok_")), &Capabilities{Wall: testWall(), Machine: conA})
	if err != nil {
		t.Fatal(err)
	}
	d := barrier(t, q, "ws_1", nil)
	c.add(2 * RunnerFresh)
	if err := q.RemoveRunner(DefaultTeam, r.MachineID()); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Sweep(); err != nil {
		t.Fatal(err)
	}
	got, _ := q.Get(DefaultTeam, d.ID)
	res, _ := ReadResult(got.Result)
	if got.State != Failed || res.Refused != MachineRemovedWhy || !res.OutcomeDue {
		t.Fatalf("the queued removal: %s %s", got.State, got.Result)
	}
	due, err := q.OutcomesDue(nil, 10)
	if err != nil || len(due) != 1 || due[0].ID != d.ID {
		t.Fatalf("due: %v %v, want the removal", due, err)
	}
}

// A turn whose workspace no turn has run in yet is on the machine it names (#650).
// It ends with that machine's removal and is not run when the machine signs in
// again, a turn made after the removal is refused, and one made once it is back
// runs. One on another machine, on a machine control never saw, or on none waits on.
func TestRemovedRunnerEndsAFirstTurn(t *testing.T) {
	q, c := open(t)
	r, err := q.RegisterRunner(DefaultTeam, "studio mac", nil, HashToken(NewID("tok_")), &Capabilities{Machine: conA})
	if err != nil {
		t.Fatal(err)
	}
	capsRunner(t, q, nil, &Capabilities{Machine: conB})
	on := func(machine, session string) Spec {
		return Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", FolderRef: refX, Machine: machine,
			Session: ids.SessionID(session), Workspace: ids.WorkspaceID("ws_" + session), Prompt: "hi"}
	}
	first, next := makeJob(t, q, on(conA, "s_a")), makeJob(t, q, on(conA, "s_a"))
	others := []Job{makeJob(t, q, on(conB, "s_b")), makeJob(t, q, on("con_00000000000000ff", "s_c")), makeJob(t, q, on("", "s_d"))}

	c.add(2 * RunnerFresh)
	if err := q.RemoveRunner(DefaultTeam, r.MachineID()); err != nil {
		t.Fatal(err)
	}
	why := RunnerRemovedWhy("studio mac")
	ended := func(when string) {
		t.Helper()
		for _, j := range []Job{first, next} {
			got, err := q.Get(DefaultTeam, j.ID)
			if err != nil {
				t.Fatal(err)
			}
			if res, _ := ReadResult(got.Result); got.State != Failed || res.Refused != why || res.Status != 409 {
				t.Errorf("%s: %s %s, want it failed with %q", when, got.State, got.Result, why)
			}
		}
	}
	ended("at the removal")
	if _, err := q.Sweep(); err != nil {
		t.Fatal(err)
	}
	for _, j := range others {
		if got, err := q.Get(DefaultTeam, j.ID); err != nil || got.State != Queued {
			t.Errorf("a turn on %q: %s %v, want it to wait on", j.Spec.Machine, got.State, err)
		}
	}
	over, err := q.SessionsOver(DefaultTeam, map[ids.SessionID]Spec{"s_a": on(conA, "s_a"), "s_b": on(conB, "s_b"), "s_d": on("", "s_d")})
	if err != nil || len(over) != 1 || over["s_a"] == nil || over["s_a"].Error() != why {
		t.Errorf("the sessions that take no more turns: %v %v", over, err)
	}
	if _, _, err := q.Create(DefaultTeam, KindTurn, "", on(conA, "s_a"), Links{}); err == nil || err.Error() != why {
		t.Errorf("a new turn: %v, want %q", err, why)
	}

	back := capsRunner(t, q, nil, &Capabilities{Machine: conA})
	again := makeJob(t, q, on(conA, "s_a"))
	took := map[string]bool{}
	for {
		j, _, ok, err := q.Take(back.ID, lease, LaneInteractive)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		took[j.ID] = true
	}
	if len(took) != 2 || !took[again.ID] || !took[others[2].ID] {
		t.Errorf("the machine that is back took %v, want the new turn %s and the one on no machine %s", took, again.ID, others[2].ID)
	}
	ended("once the machine is back")
}

// The reason told without the machine's name is the one that was given, whatever the name.
func TestUnnamedRemovedKeepsTheReason(t *testing.T) {
	const session = "this session belongs to a machine, which was removed, so the session takes no more turns; start a new session"
	const asker = "the asking session's machine was removed"
	for _, name := range []string{"attic", "the asking session's machine spare", `the asking session's machine "spare"`, "the asking session's machine ", `the asking session's machine "x" was removed`, `"`, `belongs to the machine "x", which was removed`} {
		for text, want := range map[string]string{RunnerRemovedWhy(name): session, askerRemoved(name): asker} {
			if !NamesRemoved(text) || UnnamedRemoved(text) != want {
				t.Errorf("%q: named %v, told %q, want %q", text, NamesRemoved(text), UnnamedRemoved(text), want)
			}
		}
	}
}
