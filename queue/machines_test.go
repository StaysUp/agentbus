package queue

// One id per machine (machines.go): only letting a sign-in in moves a machine
// to it, never a runner's report.

import (
	"errors"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
)

// A runner's report cannot claim another machine: not one signed in as
// another machine, and not one that named none. The machine keeps its token,
// its copies and its sessions.
func TestReportCannotClaimAnotherMachine(t *testing.T) {
	q, _ := open(t)
	tok := HashToken(NewID("tok_"))
	owner, err := q.RegisterRunner(DefaultTeam, "a", nil, tok, &Capabilities{Wall: testWall(), Machine: conA})
	if err != nil {
		t.Fatal(err)
	}
	first := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	runJob(t, q, owner, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
	other := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conB})
	unnamed := capsRunner(t, q, nil, nil)
	for _, r := range []Runner{other, unnamed} {
		_, err := q.RunnerBeat(r.ID, Beat{Generation: 1, Report: &Capabilities{Wall: testWall(), Machine: conA}, Probed: true})
		if !errors.Is(err, ErrMachineHeld) {
			t.Fatalf("a report claiming %s: %v, want ErrMachineHeld", conA, err)
		}
	}
	if rn, err := q.RunnerByToken(tok); err != nil || rn.ID != owner.ID {
		t.Fatalf("the machine's own token: %+v %v", rn, err)
	}
	if m, err := q.Machine(DefaultTeam, conA); err != nil || m.ID != owner.ID {
		t.Fatalf("the machine's row: %+v %v", m, err)
	}
	next := makeJob(t, q, Spec{Session: ids.SessionID(first.Session)})
	if got := takes(t, q, other); got != "" {
		t.Fatalf("the other runner took %s", got)
	}
	if got := takes(t, q, owner); got != next.ID {
		t.Fatalf("the machine took %q, want its session's next turn %s", got, next.ID)
	}
	// A report that names no machine keeps the one its sign-in holds.
	if _, err := q.RunnerBeat(owner.ID, Beat{Generation: 1, Report: &Capabilities{Wall: testWall()}, Probed: true}); err != nil {
		t.Fatal(err)
	}
	if m, err := q.Machine(DefaultTeam, conA); err != nil || m.ID != owner.ID {
		t.Fatalf("after a report naming none: %+v %v", m, err)
	}
}

// A sign-in retired by a newer one of its machine writes nothing, even when
// its beat was let in before the retirement: the newer one keeps the machine.
func TestRetiredSignInBeatsNothing(t *testing.T) {
	q, _ := open(t)
	old := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA})
	first := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	runJob(t, q, old, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
	again := approvedSignIn(t, q, &Capabilities{Wall: testWall(), Machine: conA})
	if _, err := q.RunnerBeat(old.ID, Beat{Generation: 5, Report: &Capabilities{Wall: testWall(), Machine: conA}, Probed: true}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the retired sign-in's beat: %v, want ErrNotFound", err)
	}
	if m, err := q.Machine(DefaultTeam, conA); err != nil || m.ID != again.ID {
		t.Fatalf("the machine's row: %+v %v, want %s", m, err, again.ID)
	}
	next := makeJob(t, q, Spec{Session: ids.SessionID(first.Session)})
	if got := takes(t, q, again); got != next.ID {
		t.Fatalf("the new sign-in took %q, want the session's next turn %s", got, next.ID)
	}
}

// A machine's attempts move with it to its new sign-in, so the runner can
// still send what its data folder holds of them: here a heartbeat and the
// finish of a turn the old sign-in started.
func TestAttemptsMoveWithTheMachine(t *testing.T) {
	q, _ := open(t)
	old := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA})
	makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	j, a, ok, _, err := q.Take(old.ID, lease, LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("take: %v %v", ok, err)
	}
	if _, _, err := q.Start(old.ID, a.ID, a.Number, lease); err != nil {
		t.Fatal(err)
	}
	again := approvedSignIn(t, q, &Capabilities{Wall: testWall(), Machine: conA})
	if _, _, err := q.Heartbeat(again.ID, a.ID, a.Number, lease); err != nil {
		t.Fatalf("the new sign-in's heartbeat of the old one's attempt: %v", err)
	}
	if _, err := q.End(again.ID, a.ID, a.Number, Finish{Status: Finished, Session: j.Session,
		Workspace: &Workspace{Kind: WorkspaceCopy, Space: j.ID}, Result: []byte(`{"changeset":"` + hexOf('1') + `"}`)}); err != nil {
		t.Fatalf("the new sign-in's finish of the old one's attempt: %v", err)
	}
}

// The machine's turns at once moves with it once, when the new sign-in is let
// in. A value set after that, null among them, holds: a report does not bring
// the old one back.
func TestTurnsAtOnceMovesOnceWithTheMachine(t *testing.T) {
	q, _ := open(t)
	old := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA, Inventory: inventoryOf(6)})
	setAtOnce(t, q, old, 5)
	again := approvedSignIn(t, q, &Capabilities{Wall: testWall(), Machine: conA, Inventory: inventoryOf(6)})
	if again.Capacity != 5 || !again.CapacitySet {
		t.Fatalf("the new sign-in: capacity %d set %v, want the machine's 5", again.Capacity, again.CapacitySet)
	}
	if got, err := q.SetTurnsAtOnce(DefaultTeam, conA, nil); err != nil || got.Capacity != 3 || got.CapacitySet {
		t.Fatalf("back to the default: %+v %v", got, err)
	}
	if _, err := q.RunnerBeat(again.ID, Beat{Generation: 1, Report: &Capabilities{Wall: testWall(), Machine: conA, Inventory: inventoryOf(6)}, Probed: true}); err != nil {
		t.Fatal(err)
	}
	if m, err := q.Machine(DefaultTeam, conA); err != nil || m.Capacity != 3 || m.CapacitySet {
		t.Fatalf("after its report: %+v %v, want the default 3", m, err)
	}
}

// approvedSignIn is a new sign-in of caps' machine that the person approved
// (agentbus join): the one step that moves a machine whose runner is live.
func approvedSignIn(t *testing.T, q *Queue, caps *Capabilities) Runner {
	t.Helper()
	l, err := q.StartLogin(DefaultTeam, "again", nil, HashToken(NewID("tok_")), "BCDFGHJK", caps)
	if err != nil {
		t.Fatal(err)
	}
	rn, err := q.ApproveLogin(DefaultTeam, l.ID, "BCDFGHJK")
	if err != nil {
		t.Fatal(err)
	}
	return rn
}

// An enroll with control's enrollment token does not take a machine whose
// runner is live: it is refused, and the machine keeps its sign-in, its
// token and its sessions. Once that runner has not been seen for
// RunnerFresh, an enroll takes the machine as before.
func TestEnrollDoesNotTakeALiveMachine(t *testing.T) {
	q, c := open(t)
	tok := HashToken(NewID("tok_"))
	owner, err := q.RegisterRunner(DefaultTeam, "a", nil, tok, &Capabilities{Wall: testWall(), Machine: conA})
	if err != nil {
		t.Fatal(err)
	}
	first := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	runJob(t, q, owner, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
	if _, err := q.RegisterRunner(DefaultTeam, "b", nil, HashToken(NewID("tok_")), &Capabilities{Wall: testWall(), Machine: conA}); !errors.Is(err, ErrMachineHeld) {
		t.Fatalf("an enroll naming a live machine: %v, want ErrMachineHeld", err)
	}
	if rn, err := q.RunnerByToken(tok); err != nil || rn.ID != owner.ID {
		t.Fatalf("the machine's own token: %+v %v", rn, err)
	}
	if m, err := q.Machine(DefaultTeam, conA); err != nil || m.ID != owner.ID {
		t.Fatalf("the machine's row: %+v %v", m, err)
	}
	next := makeJob(t, q, Spec{Session: ids.SessionID(first.Session)})
	if got := takes(t, q, owner); got != next.ID {
		t.Fatalf("the machine took %q, want its session's next turn %s", got, next.ID)
	}
	c.add(RunnerFresh + time.Second)
	again, err := q.RegisterRunner(DefaultTeam, "c", nil, HashToken(NewID("tok_")), &Capabilities{Wall: testWall(), Machine: conA})
	if err != nil {
		t.Fatalf("an enroll naming a machine whose runner is gone: %v", err)
	}
	if m, err := q.Machine(DefaultTeam, conA); err != nil || m.ID != again.ID {
		t.Fatalf("the machine's row after: %+v %v, want %s", m, err, again.ID)
	}
}
