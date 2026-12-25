package queue

import (
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/staysup/agentbus/ids"
)

// queueRemoval queues r on machine conA and answers its job.
func queueRemoval(t *testing.T, q *Queue, r Removal) Job {
	t.Helper()
	r.Event, r.Seq, r.Why = "evt_"+NewID(""), 1<<40, "person"
	if n, gone, err := q.QueueRemoval(DefaultTeam, r, conA); err != nil || n != 1 || len(gone) != 0 {
		t.Fatalf("queue the removal: %d made, gone %v, %v", n, gone, err)
	}
	all, err := q.List(DefaultTeam, Filter{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range all {
		if j.Kind == KindRemove && j.Spec.Remove.Event == r.Event {
			return j
		}
	}
	t.Fatal("no remove job")
	return Job{}
}

// endAs takes the job want on a and ends it with status and res.
func endAs(t *testing.T, q *Queue, a Runner, want, status string, res Result) {
	t.Helper()
	j, att, ok, _, err := q.Take(a.ID, lease, LaneInteractive)
	if err != nil || !ok || j.ID != want {
		t.Fatalf("taken %v %s %q (%v), want %s", ok, j.Kind, j.ID, err, want)
	}
	if _, _, err := q.Start(a.ID, att.ID, att.Number, lease); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res)
	f := Finish{Status: status, Result: b}
	if status == Failed {
		f.Reason = ReasonSetup
	}
	if _, err := q.End(a.ID, att.ID, att.Number, f); err != nil {
		t.Fatal(err)
	}
}

// The copy a removal took is closed for the next turn even when the home could
// not be removed (Agy review, P1: the workspace's every later turn failed with
// its copy gone). One that left the copy closes nothing.
func TestRemovalClosesTheCopyWhateverBecameOfTheHome(t *testing.T) {
	for name, tc := range map[string]struct {
		status string
		res    Result
		closed bool
	}{
		"copy gone, home failed": {Failed, Result{Refused: "the home", CopyGone: true}, true},
		"copy gone, home kept":   {Finished, Result{CopyGone: true, Removed: &RemovedFiles{Copy: true, Kept: "the home stays"}}, true},
		"copy failed":            {Failed, Result{Refused: "the copy", Removed: &RemovedFiles{Home: true}}, false},
		"copy kept":              {Finished, Result{Removed: &RemovedFiles{Home: true, Kept: "the copy stays"}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			q, a, ws, session, held, beat := heldWorkspace(t)
			beat(true)
			endAs(t, q, a, held.ID, Finished, Result{Changeset: hexOf('2'), Checkpoint: "cp2"})
			rm := queueRemoval(t, q, Removal{Session: session, Workspace: ws, Copy: true})
			endAs(t, q, a, rm.ID, tc.status, tc.res)
			next := wsTurn(t, q, string(ws), session, "", false)
			got, err := q.Get(DefaultTeam, next.ID)
			if err != nil || got.Workspace == nil || got.Workspace.CopyClosed != tc.closed {
				t.Errorf("the next turn's workspace: %+v %v, want its copy closed %v", got.Workspace, err, tc.closed)
			}
		})
	}
}

// A removed session's work ends at once: what no runner has is withdrawn, one a
// full disk holds and a message a working turn has claimed too, and what runs is
// asked to stop and says why once it has. A turn of another session of the
// workspace stays, and so does an on elsewhere that watches the session.
func TestEndSessionEndsItsWork(t *testing.T) {
	q, a, ws, session, held, beat := heldWorkspace(t)
	other := wsTurn(t, q, string(ws), "s_other", "", false)
	into, err := q.RegisterWatchOn(DefaultTeam, OnTurnCompleted, OnFilter{Session: "s_third"}, session, "", "k-into", Maker{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	watches, err := q.RegisterWatchOn(DefaultTeam, OnTurnCompleted, OnFilter{Session: session}, "s_other", "", "k-watch", Maker{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := q.EndSession(DefaultTeam, session); err != nil {
			t.Fatal(err)
		}
	}
	if j, err := q.Get(DefaultTeam, held.ID); err != nil || j.State != Cancelled || j.Reason != ReasonSessionRemoved || j.Ended == nil {
		t.Errorf("the held turn: %+v %v, want it withdrawn as %q", j, err, ReasonSessionRemoved)
	}
	if st, _ := jobState(t, q, other.ID); st != Queued {
		t.Errorf("another session's turn: %s, want still queued", st)
	}
	live, err := q.ListOns(DefaultTeam)
	if err != nil || len(live) != 1 || live[0].ID != watches.ID {
		t.Errorf("live ons %+v (%v), want %s alone, not %s", live, err, watches.ID, into.ID)
	}
	beat(true)
	endAs(t, q, a, other.ID, Finished, Result{})

	// A running turn, and a message it claimed.
	run := wsTurn(t, q, string(ws), "s_other", "", false)
	_, att, ok, _, err := q.Take(a.ID, lease, LaneInteractive)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, _, err := q.Start(a.ID, att.ID, att.Number, lease); err != nil {
		t.Fatal(err)
	}
	msg := wsTurn(t, q, string(ws), "s_other", "", false)
	notes, err := q.AttemptNotes(a.ID, att.ID, att.Number, true)
	if err != nil || len(notes) != 1 {
		t.Fatalf("notes %+v %v", notes, err)
	}
	if got, err := q.ClaimNotes(a.ID, att.ID, att.Number, []int64{notes[0].ID}); err != nil || len(got) != 1 {
		t.Fatalf("claimed %v %v", got, err)
	}
	if err := q.EndSession(DefaultTeam, "s_other"); err != nil {
		t.Fatal(err)
	}
	if _, stop, err := q.Heartbeat(a.ID, att.ID, att.Number, lease); err != nil || !stop {
		t.Errorf("the runner hears stop %v (%v)", stop, err)
	}
	if got, err := q.StoppedWith(DefaultTeam, "s_other"); err != nil || len(got) != 1 || got[0] != run.Turn {
		t.Errorf("stopped %v (%v), want the running turn %s", got, err, run.Turn)
	}
	if _, err := q.End(a.ID, att.ID, att.Number, Finish{Status: Cancelled}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{run.ID, msg.ID} {
		if j, err := q.Get(DefaultTeam, id); err != nil || j.State != Cancelled || j.Reason != ReasonSessionRemoved {
			t.Errorf("%s after the stop: %s %q %v", id, j.State, j.Reason, err)
		}
	}
	if j, _, ok, _, err := q.Take(a.ID, lease, LaneInteractive); err != nil || ok {
		t.Errorf("a removed session's work was handed out: %s %v", j.ID, err)
	}
}

// A running turn whose runner is lost after the removal says the same reason.
func TestLostTurnOfARemovedSessionSaysSo(t *testing.T) {
	q, a, _, session, held, beat := heldWorkspace(t)
	beat(true)
	_, att, ok, _, err := q.Take(a.ID, lease, LaneInteractive)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, _, err := q.Start(a.ID, att.ID, att.Number, lease); err != nil {
		t.Fatal(err)
	}
	if err := q.EndSession(DefaultTeam, session); err != nil {
		t.Fatal(err)
	}
	if err := q.tx(func(tx *sql.Tx) error {
		_, err := sweepTx(tx, q.txNow().Add(2*lease), 0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if j, err := q.Get(DefaultTeam, held.ID); err != nil || j.State != Cancelled || j.Reason != ReasonSessionRemoved {
		t.Errorf("the lost turn: %s %q %v", j.State, j.Reason, err)
	}
}

// A removed agent's home goes though a full disk holds a turn of that agent,
// which would wait for the room the removal makes (Agy review, P2). The held
// turn does not start beside the removal when room comes back, and ends with it.
func TestAgentRemovalPassesAHeldTurn(t *testing.T) {
	q, a, ws, session, plain, beat := heldWorkspace(t)
	const agent = ids.AgentID("a_0123456789abcdef")
	saveAgents(t, q, string(agent))
	beat(true)
	endAs(t, q, a, plain.ID, Finished, Result{Changeset: hexOf('2'), Checkpoint: "cp2"})
	mk := func() Job {
		j, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true, Workspace: ws,
			Session: ids.SessionID(session), Prompt: "hi", AgentID: agent, AgentBox: "none", AgentHome: HomeAgent}, Links{})
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	endAs(t, q, a, mk().ID, Finished, Result{Changeset: hexOf('3'), Checkpoint: "cp3"})
	beat(false)
	held := mk()
	rm := queueRemoval(t, q, Removal{Agent: agent})
	j, att, ok, _, err := q.Take(a.ID, lease, LaneInteractive)
	if err != nil || !ok || j.ID != rm.ID {
		t.Fatalf("taken %v %s (%v), want the removal %s past the held turn", ok, j.ID, err, rm.ID)
	}
	beat(true)
	if j, _, ok, _, err := q.Take(a.ID, lease, LaneInteractive); err != nil || ok {
		t.Fatalf("taken %s (%v) while its agent's home is being removed", j.ID, err)
	}
	endJobOf(t, q, a, att)
	if st, why := jobState(t, q, held.ID); st != Failed || why != AgentRemovedBeforeStart {
		t.Errorf("the held turn: %s %q, want failed with %q", st, why, AgentRemovedBeforeStart)
	}
}

// A session with no workspace and no copy recorded is found by where its turns
// ran, and its removal still stands in its lane, behind a turn that waits
// (Agy review, P3).
func TestRemovalOfALegacySessionStandsInItsLane(t *testing.T) {
	q, _ := open(t)
	a := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA})
	first := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA})
	endAs(t, q, a, first.ID, Finished, Result{})
	if _, err := q.db.Exec(`DELETE FROM copies`); err != nil {
		t.Fatal(err)
	}
	if n, _, err := q.QueueRemoval(DefaultTeam, Removal{Event: "evt_legacy", Seq: 1, Why: "person", Session: first.Session}, ""); err != nil || n != 1 {
		t.Fatalf("queue the removal: %d %v", n, err)
	}
	var key string
	if err := q.db.QueryRow(`SELECT COALESCE(` + jobCopyKey("jobs") + `, '') FROM jobs WHERE kind = 'remove'`).Scan(&key); err != nil || key != first.Session {
		t.Errorf("the removal's lane is %q (%v), want the session's %q", key, err, first.Session)
	}
}

// Control says whether a removal takes the copy. A runner that answers its copy
// gone to a removal of the home only, in a workspace another open session uses,
// closes nothing: the next turn is not told to make a new copy, and that
// session's held turn stays queued.
func TestHomeOnlyRemovalClosesNothingWhateverTheRunnerSays(t *testing.T) {
	q, a, ws, session, _, _ := heldWorkspace(t)
	other := wsTurn(t, q, string(ws), "s_other", "", false)
	rm := queueRemoval(t, q, Removal{Session: session, Workspace: ws, Shared: true})
	endAs(t, q, a, rm.ID, Finished, Result{CopyGone: true, Removed: &RemovedFiles{Home: true}})
	if st, why := jobState(t, q, other.ID); st != Queued {
		t.Errorf("the open session's held turn: %s %q, want still queued", st, why)
	}
	next := wsTurn(t, q, string(ws), "s_other", "", false)
	if got, err := q.Get(DefaultTeam, next.ID); err != nil || got.Workspace == nil || got.Workspace.CopyClosed {
		t.Errorf("the open session's next turn: %+v %v, want its copy not closed", got.Workspace, err)
	}
}
