package queue

import (
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/staysup/agentbus/ids"
)

// laneOf is the lane of a take for folder jobs, or else the interactive one,
// for tests that take either.
func laneOf(folders bool) Lane {
	if folders {
		return LaneFolders
	}
	return LaneInteractive
}

// delegated makes a turn an agent asked for, in a new session of a tree the
// person's session p is the root of.
func delegated(t *testing.T, q *Queue) Job {
	t.Helper()
	j, err := askTurn(q, asked("p", NewID("t_"), "p", 1), "")
	if err != nil {
		t.Fatal(err)
	}
	return j
}

// isDelegated reads the one rule for j, from the queue.
func isDelegated(t *testing.T, q *Queue, j Job) bool {
	t.Helper()
	d, err := q.JobDelegated(DefaultTeam, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func takeLane(t *testing.T, q *Queue, r Runner, l Lane) (Job, bool) {
	t.Helper()
	j, _, ok, _, err := q.Take(r.ID, lease, l)
	if err != nil {
		t.Fatal(err)
	}
	return j, ok
}

// The person's turns are not counted: with one delegated place, every turn the
// person sends is taken at once beside a delegated turn that holds it. The
// machine's turns at once is read at every take, so raising it on its row lets
// the next delegated turn in with no restart, and lowering it holds the next
// one. (His call, 2026-11-26:
// four of his messages waited 10+ minutes behind builders his coordinator
// started.)
func TestPersonsTurnsAreNotCounted(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 1)
	for range 3 {
		delegated(t, q)
	}
	if _, ok := takeLane(t, q, r, LaneDelegated); !ok {
		t.Fatal("no first delegated turn")
	}
	if _, ok := takeLane(t, q, r, LaneDelegated); ok {
		t.Fatal("a second delegated turn was taken at a limit of 1")
	}
	for i := range 5 {
		p := job(t, q, "")
		if j, ok := takeLane(t, q, r, LaneInteractive); !ok || j.ID != p.ID {
			t.Fatalf("the person's turn %d waited: %v %s", i, ok, j.ID)
		}
	}
	// The interactive lane never hands out delegated work, nor the reverse.
	if j, ok := takeLane(t, q, r, LaneInteractive); ok {
		t.Fatalf("the interactive lane took %s", j.ID)
	}
	c, err := q.Delegated(DefaultTeam)
	if err != nil || c.Busy[r.ID] != 1 || c.Waiting != 2 {
		t.Fatalf("counts: %+v %v, want 1 busy, 2 waiting", c, err)
	}
	setAtOnce(t, q, r, 2)
	if _, ok := takeLane(t, q, r, LaneDelegated); !ok {
		t.Fatal("no delegated turn after the limit was raised")
	}
	setAtOnce(t, q, r, 1)
	if _, ok := takeLane(t, q, r, LaneDelegated); ok {
		t.Fatal("a delegated turn was taken past a lowered limit")
	}
	c, err = q.Delegated(DefaultTeam)
	if err != nil || c.Busy[r.ID] != 2 || c.Waiting != 1 {
		t.Fatalf("counts: %+v %v, want 2 busy, 1 waiting", c, err)
	}
}

// Which turns are delegated: one rule, the job's tree is not its own session.
// A turn an agent asked for is; the person's own turn is not, nor the
// person's message into a session an agent started.
func TestWhichTurnsAreDelegated(t *testing.T) {
	q, _ := open(t)
	if p := job(t, q, ""); isDelegated(t, q, p) {
		t.Fatalf("the person's turn is delegated: %+v", p)
	}
	a := delegated(t, q)
	if !isDelegated(t, q, a) {
		t.Fatalf("an asked turn is not delegated: tree %q session %q", a.Tree, a.Session)
	}
	m, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Session: ids.SessionID(a.Session), Prompt: "and this"}, Links{})
	if err != nil {
		t.Fatal(err)
	}
	if isDelegated(t, q, m) {
		t.Fatalf("the person's message into an asked session is delegated: %+v", m)
	}
	// The SQL rule and Job.Delegated agree: the queue counts what the job says.
	r := runner(t, q, 64)
	got, _, ok, _, err := q.Take(r.ID, lease, LaneDelegated)
	if err != nil || !ok || got.ID != a.ID {
		t.Fatalf("delegated lane: %v %v %s, want the asked turn", ok, err, got.ID)
	}
	if got, ok := takeLane(t, q, r, LaneInteractive); !ok || isDelegated(t, q, got) {
		t.Fatalf("interactive lane: %v %+v, want the person's turn", ok, got)
	}
}

// A take for no known lane is refused.
func TestUnknownLane(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 1)
	if _, _, _, _, err := q.Take(r.ID, lease, "turns"); err == nil {
		t.Fatal("a take for lane turns was accepted")
	}
}

// wsTurn makes a turn in workspace ws: the person's (links empty) or one an
// agent asked for, in a new session of root's tree (asker true). session ""
// opens a new session.
func wsTurn(t *testing.T, q *Queue, ws, session, root string, asker bool) Job {
	t.Helper()
	sp := Spec{Harness: "claude", Workspace: ids.WorkspaceID(ws), Session: ids.SessionID(session), Prompt: "hi"}
	var j Job
	var err error
	if asker {
		j, _, err = q.CreateTurnLinked(DefaultTeam, "", sp, asked(root, NewID("t_"), root, 1), testLimits, nil)
	} else {
		j, _, err = q.Create(DefaultTeam, KindTurn, "", sp, Links{})
	}
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func endJobOf(t *testing.T, q *Queue, r Runner, a Attempt) {
	t.Helper()
	if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
		t.Fatal(err)
	}
	if _, err := q.End(r.ID, a.ID, a.Number, Finish{Status: Finished}); err != nil {
		t.Fatal(err)
	}
}

// The 2026-11-26 case (Grok review evt_e3e61c1e333c80c6, P1): the person's
// coordinator asked for builders in its own workspace (ask_agent opens their
// sessions there), they queued while its turn ran, and the person's next
// message waited behind all of them. A queued delegated turn holds no copy, so
// the person's message goes first; a delegated turn a runner holds still
// blocks it, as one copy runs one turn at a time. A reply delivered into the
// person's own session goes ahead the same way.
func TestPersonsMessageGoesAheadOfQueuedDelegatedWork(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 64)
	first := wsTurn(t, q, "ws_coord", "s_coord", "", false)
	_, fa, ok, _, err := q.Take(r.ID, lease, LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("the person's first turn: %v %v", ok, err)
	}
	var builders []Job
	for range 3 {
		builders = append(builders, wsTurn(t, q, "ws_coord", "", first.Session, true))
	}
	endJobOf(t, q, r, fa)
	msg := wsTurn(t, q, "ws_coord", first.Session, "", false)
	if ahead, err := q.TurnsAhead(DefaultTeam, msg.ID); err != nil || len(ahead) != 0 {
		t.Fatalf("ahead of the person's message: %v %v, want none", ahead, err)
	}
	if j, ok := takeLane(t, q, r, LaneDelegated); ok {
		t.Fatalf("the delegated lane took %s before the person's message", j.ID)
	}
	got, ma, ok, _, err := q.Take(r.ID, lease, LaneInteractive)
	if err != nil || !ok || got.ID != msg.ID {
		t.Fatalf("the person's message: %v %v %s", ok, err, got.ID)
	}
	// While it runs nothing else of the workspace starts.
	if j, ok := takeLane(t, q, r, LaneDelegated); ok {
		t.Fatalf("a builder started beside the person's turn on one copy: %s", j.ID)
	}
	endJobOf(t, q, r, ma)
	// A builder now runs; a reply into the person's session waits for it only.
	b1, ba, ok, _, err := q.Take(r.ID, lease, LaneDelegated)
	if err != nil || !ok || b1.ID != builders[0].ID {
		t.Fatalf("the first builder: %v %v %s", ok, err, b1.ID)
	}
	reply, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Workspace: "ws_coord", Session: ids.SessionID(first.Session), Prompt: "[AgentBus] reply"},
		Links{ResultOf: &ResultOf{Job: b1.ID, Kind: KindTurn}})
	if err != nil {
		t.Fatal(err)
	}
	if ahead, err := q.TurnsAhead(DefaultTeam, reply.ID); err != nil || len(ahead) != 1 || ahead[0] != b1.ID {
		t.Fatalf("ahead of the reply: %v %v, want only the running builder", ahead, err)
	}
	endJobOf(t, q, r, ba)
	if j, ok := takeLane(t, q, r, LaneDelegated); ok {
		t.Fatalf("the delegated lane took %s before the reply", j.ID)
	}
	if got, ok := takeLane(t, q, r, LaneInteractive); !ok || got.ID != reply.ID {
		t.Fatalf("the reply: %v %s", ok, got.ID)
	}
}

// What the lane order keeps: a session's own turns run in the order they were
// made, so the person's message into an asked session waits for that
// session's earlier turn (and both go ahead of other queued delegated work);
// and no job passes a discard, update, close or put-away either way.
func TestLaneOrderKeepsSessionsAndBarriers(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 64)
	first := wsTurn(t, q, "ws_w", "s_w", "", false)
	_, fa, _, _, _ := q.Take(r.ID, lease, LaneInteractive)
	other := wsTurn(t, q, "ws_w", "", first.Session, true)
	asked := wsTurn(t, q, "ws_w", "", first.Session, true)
	msg := wsTurn(t, q, "ws_w", asked.Session, "", false)
	endJobOf(t, q, r, fa)
	if ahead, _ := q.TurnsAhead(DefaultTeam, msg.ID); len(ahead) != 1 || ahead[0] != asked.ID {
		t.Fatalf("ahead of a message into an asked session: %v, want its own earlier turn only", ahead)
	}
	if ahead, _ := q.TurnsAhead(DefaultTeam, other.ID); len(ahead) != 2 {
		t.Fatalf("ahead of the other builder: %v, want the asked session's two turns", ahead)
	}
	if got, ok := takeLane(t, q, r, LaneDelegated); !ok || got.ID != asked.ID {
		t.Fatalf("first taken: %v %s, want the asked session's turn", ok, got.ID)
	}

	// A close made after a queued builder runs after it, and the person's
	// turn made after the close runs after the close.
	q2, _ := open(t)
	r2 := runner(t, q2, 64)
	p := wsTurn(t, q2, "ws_c", "s_c", "", false)
	_, pa, _, _, _ := q2.Take(r2.ID, lease, LaneInteractive)
	b := wsTurn(t, q2, "ws_c", "", p.Session, true)
	cl, _, err := q2.create(DefaultTeam, KindClose, "", Spec{Workspace: "ws_c"}, Links{}, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	m := wsTurn(t, q2, "ws_c", p.Session, "", false)
	endJobOf(t, q2, r2, pa)
	if ahead, _ := q2.TurnsAhead(DefaultTeam, m.ID); len(ahead) != 2 || ahead[0] != b.ID || ahead[1] != cl.ID {
		t.Fatalf("ahead of the turn after a close: %v, want the builder and the close", ahead)
	}
	if j, ok := takeLane(t, q2, r2, LaneInteractive); ok {
		t.Fatalf("the interactive lane passed the close: %s", j.ID)
	}
}

// Waiting is counted per runner for the turns bound to it: by its machine
// here. A turn that names no machine counts in the total only. (Grok review
// evt_e3e61c1e333c80c6, P3: waiting was reported for all runners only.)
func TestWaitingPerRunner(t *testing.T) {
	q, _ := open(t)
	a, err := q.RegisterRunner(DefaultTeam, "a", nil, HashToken(NewID("tok_")), &Capabilities{Wall: testWall(), Machine: conA})
	if err != nil {
		t.Fatal(err)
	}
	b, err := q.RegisterRunner(DefaultTeam, "b", nil, HashToken(NewID("tok_")), &Capabilities{Wall: testWall(), Machine: conB})
	if err != nil {
		t.Fatal(err)
	}
	a, b = setAtOnce(t, q, a, 1), setAtOnce(t, q, b, 1)
	mk := func(machine string) {
		t.Helper()
		if _, _, err := q.CreateTurnLinked(DefaultTeam, "", Spec{Harness: "claude", FolderRef: refX, Machine: machine, Prompt: "hi"},
			asked("p", NewID("t_"), "p", 1), testLimits, nil); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		mk(conA)
	}
	mk(conB)
	if _, ok := takeLane(t, q, a, LaneDelegated); !ok {
		t.Fatal("runner a took nothing")
	}
	// Made after the take, so runner a's one place goes to a turn bound to it
	// whatever the order of turns made in the same instant (Codex review
	// t_eab7dbd40f6e09d4: it took the unbound one 3 times in 20).
	mk("")
	c, err := q.Delegated(DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	if c.Busy[a.ID] != 1 || c.WaitingFor[a.ID] != 2 || c.WaitingFor[b.ID] != 1 || c.Waiting != 4 {
		t.Fatalf("counts: %+v, want a 1 busy 2 waiting, b 1 waiting, 4 in all", c)
	}
}

// Codex review evt_ffeb7b5ccdb2ee05: a turn an agent asks for in its own root
// session (tree == session) is still delegated. With the one place taken, it
// waits, and the counts say so.
func TestAgentTurnInItsRootSessionIsDelegated(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 1)
	delegated(t, q)
	if _, ok := takeLane(t, q, r, LaneDelegated); !ok {
		t.Fatal("the first delegated turn was not taken")
	}
	own, _, err := q.CreateTurnLinked(DefaultTeam, "", Spec{Harness: "claude", Session: "p", Prompt: "again"},
		asked("p", NewID("t_"), "p", 1), testLimits, nil)
	if err != nil {
		t.Fatal(err)
	}
	if own.Tree != own.Session || !isDelegated(t, q, own) {
		t.Fatalf("tree %q session %q delegated %v, want a delegated turn in its root session", own.Tree, own.Session, isDelegated(t, q, own))
	}
	if j, ok := takeLane(t, q, r, LaneInteractive); ok {
		t.Fatalf("the interactive lane took the agent's turn %s", j.ID)
	}
	if j, ok := takeLane(t, q, r, LaneDelegated); ok {
		t.Fatalf("the agent's turn %s passed the limit of 1", j.ID)
	}
	c, err := q.Delegated(DefaultTeam)
	if err != nil || c.Busy[r.ID] != 1 || c.Waiting != 1 {
		t.Fatalf("counts: %+v %v, want 1 busy and the agent's turn waiting", c, err)
	}
}

// A reply from one of the person's sessions into another keeps the asker's
// tree, yet lands in a session the person started: it is the person's work,
// never waiting for a delegated place. The receiving session decides, not the
// reply's tree. (Codex review t_eab7dbd40f6e09d4, P2.)
func TestReplyBetweenPersonsSessionsIsNotDelegated(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 1)
	for _, s := range []ids.SessionID{"s_a", "s_b"} {
		if _, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Session: s, Prompt: "mine"}, Links{}); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if _, ok := takeLane(t, q, r, LaneInteractive); !ok {
			t.Fatal("the person's turn was not taken")
		}
	}
	delegated(t, q)
	if _, ok := takeLane(t, q, r, LaneDelegated); !ok {
		t.Fatal("the delegated turn was not taken")
	}
	reply, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Session: "s_b", Prompt: "the result"},
		Links{ResultOf: &ResultOf{Job: NewID("job_"), Kind: KindTurn}, Chain: &Chain{Root: "s_a"}})
	if err != nil {
		t.Fatal(err)
	}
	if reply.Tree != "s_a" || isDelegated(t, q, reply) {
		t.Fatalf("tree %q delegated %v, want the asker's tree and not delegated", reply.Tree, isDelegated(t, q, reply))
	}
	// Into a session an agent started, a reply still waits for a place.
	asked := delegated(t, q)
	into, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Session: ids.SessionID(asked.Session), Prompt: "the result"},
		Links{ResultOf: &ResultOf{Job: NewID("job_"), Kind: KindTurn}, Chain: &Chain{Root: "p"}})
	if err != nil {
		t.Fatal(err)
	}
	if !isDelegated(t, q, into) {
		t.Fatal("a reply into a session an agent started is not delegated")
	}
}

// Housekeeping never waits for the turn limit, and a stopped turn frees its
// workspace once it ends (0.6.10, his call 2026-11-30). Both were seen on
// 2026-11-26 and 11-27 and checked against the record on 11-30: the five
// Closes that waited 6 to 8 minutes behind builders ran before the
// interactive lane (aded873); since it, every Close started within 0.04 s.
// The "stopped turn" that held a workspace for a minute was a second turn, a
// reply delivered into that session, still running; the stopped one had
// ended within seconds. This test keeps both true.
func TestHousekeepingIsNotCountedAndAStoppedTurnFreesItsLane(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 1) // one place in all: the delegated turn takes it
	delegated(t, q)
	delegated(t, q)
	if _, ok := takeLane(t, q, r, LaneDelegated); !ok {
		t.Fatal("no delegated turn")
	}
	if _, ok := takeLane(t, q, r, LaneDelegated); ok {
		t.Fatal("a second delegated turn passed the limit")
	}
	// A Close and a Discard of other workspaces start at once, though every
	// delegated place is busy and a delegated turn waits.
	for _, kind := range []string{KindClose, KindDiscard} {
		ws := ids.WorkspaceID("ws_" + kind)
		j, _, err := q.create(DefaultTeam, kind, "", Spec{Workspace: ws}, Links{}, nil, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := takeLane(t, q, r, LaneInteractive); !ok || got.ID != j.ID {
			t.Fatalf("the %s waited for the turn limit: %v %s", kind, ok, got.ID)
		}
	}

	// A running turn of the person's, stopped. The close made after it waits
	// while it runs, the stop's ask too, and goes as soon as the turn ends.
	p := wsTurn(t, q, "ws_s", "s_s", "", false)
	_, pa, ok, _, err := q.Take(r.ID, lease, LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("take the person's turn: %v %v", ok, err)
	}
	if _, _, err := q.Start(r.ID, pa.ID, pa.Number, lease); err != nil {
		t.Fatal(err)
	}
	cl, _, err := q.create(DefaultTeam, KindClose, "", Spec{Workspace: "ws_s"}, Links{}, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Cancel(DefaultTeam, p.ID); err != nil {
		t.Fatal(err)
	}
	if j, ok := takeLane(t, q, r, LaneInteractive); ok {
		t.Fatalf("%s passed a turn still running", j.ID)
	}
	if busy, err := q.jobsInFlight(DefaultTeam, "ws_s", `'turn'`); err != nil || !busy {
		t.Fatalf("the running turn: in flight %v %v, want true", busy, err)
	}
	if _, err := q.End(r.ID, pa.ID, pa.Number, Finish{Status: Cancelled}); err != nil {
		t.Fatal(err)
	}
	if busy, err := q.jobsInFlight(DefaultTeam, "ws_s", `'turn'`); err != nil || busy {
		t.Fatalf("the stopped turn: in flight %v %v, want false once it ended", busy, err)
	}
	if got, ok := takeLane(t, q, r, LaneInteractive); !ok || got.ID != cl.ID {
		t.Fatalf("after the stopped turn ended: %v %s, want the close %s", ok, got.ID, cl.ID)
	}
}

// A turn held by a full disk holds no place in its workspace's order: a
// discard made after it is taken at once, while the turn itself is not
// handed out until the runner takes turns again (Codex review of the disk
// step, P1: the held turn kept the discard behind it).
func TestHeldTurnYieldsToLaterJobs(t *testing.T) {
	q, _ := open(t)
	a := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA})
	first := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	runJob(t, q, a, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
	ws := ids.WorkspaceID(first.Session)
	held := wsTurn(t, q, string(ws), first.Session, "", false)
	beat := func(gen int64, taking bool) {
		t.Helper()
		if _, err := q.RunnerBeat(a.ID, Beat{Generation: gen, Report: &Capabilities{Wall: testWall(), Machine: conA,
			Storage: &StorageReport{State: DiskFull, Taking: &taking}}}); err != nil {
			t.Fatal(err)
		}
	}
	beat(1, false)
	d, created, err := q.Discard(DefaultTeam, ws, conA, nil)
	if err != nil || !created {
		t.Fatalf("discard: created %v err %v", created, err)
	}
	if got := takes(t, q, a); got != d.ID {
		t.Fatalf("taken %q, want the discard %s ahead of the held turn %s", got, d.ID, held.ID)
	}
	if j, ok := takeLane(t, q, a, LaneDelegated); ok {
		t.Fatalf("the delegated lane took %s while the runner takes no turns", j.ID)
	}
}

// A workspace's first turn held by a full disk, which has no copy yet, holds
// no place either: a close made after it is taken (Codex review of the disk
// step, P2: the hold read the copy row only). Once the close finished, the
// held turn ends failed, saying its workspace was closed, never queued on.
func TestHeldFirstTurnYieldsToClose(t *testing.T) {
	q, _ := open(t)
	a := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA})
	taking := false
	if _, err := q.RunnerBeat(a.ID, Beat{Generation: 1, Report: &Capabilities{Wall: testWall(), Machine: conA,
		Storage: &StorageReport{State: DiskFull, Taking: &taking}}}); err != nil {
		t.Fatal(err)
	}
	held := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	ws := CopyKey(held.Spec.Workspace, held.Session)
	cl, created, err := q.CloseWorkspace(DefaultTeam, ws, conA, nil)
	if err != nil || !created {
		t.Fatalf("close: created %v err %v", created, err)
	}
	j, att, ok, _, err := q.Take(a.ID, lease, LaneInteractive)
	if err != nil || !ok || j.ID != cl.ID {
		t.Fatalf("taken %v %q %v, want the close %s ahead of the held first turn %s", ok, j.ID, err, cl.ID, held.ID)
	}
	endJobOf(t, q, a, att)
	if st, why := jobState(t, q, held.ID); st != Failed || why != ClosedBeforeStart {
		t.Fatalf("the held turn after the close: %s %q, want failed with %q", st, why, ClosedBeforeStart)
	}
}

// jobState is job id's state and, when it was refused, why.
func jobState(t *testing.T, q *Queue, id string) (state, refused string) {
	t.Helper()
	got, err := q.Get(DefaultTeam, id)
	if err != nil {
		t.Fatal(err)
	}
	var res Result
	if len(got.Result) > 0 {
		_ = json.Unmarshal(got.Result, &res)
	}
	return got.State, res.Refused
}

// heldWorkspace is a runner on a full disk with a workspace whose copy its
// first turn made, and a turn of that workspace's session held, queued. beat
// reports the disk full (false) or with room (true).
func heldWorkspace(t *testing.T) (q *Queue, a Runner, ws ids.WorkspaceID, session string, held Job, beat func(bool)) {
	t.Helper()
	q, _ = open(t)
	a = capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA})
	first := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	runJob(t, q, a, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
	ws = CopyKey(first.Spec.Workspace, first.Session)
	gen := int64(0)
	beat = func(taking bool) {
		t.Helper()
		gen++
		state := DiskFull
		if taking {
			state = DiskOK
		}
		if _, err := q.RunnerBeat(a.ID, Beat{Generation: gen, Report: &Capabilities{Wall: testWall(), Machine: conA,
			Storage: &StorageReport{State: state, Taking: &taking}}}); err != nil {
			t.Fatal(err)
		}
	}
	beat(false)
	held = wsTurn(t, q, string(ws), first.Session, "", false)
	return q, a, ws, first.Session, held, beat
}

// The close that passed a held turn ends it in the write that ends the close
// (Agy review, P2: a sweep up to a second later left it queued, so a turn
// sent again right away became a steer of it, hidden from the turns list).
// A turn sent right after the close's end is a turn of its own, and runs
// once space returns.
func TestCloseEndsHeldTurnInItsOwnEnd(t *testing.T) {
	q, a, ws, session, held, beat := heldWorkspace(t)
	if _, _, err := q.CloseWorkspace(DefaultTeam, ws, conA, nil); err != nil {
		t.Fatal(err)
	}
	_, att, ok, _, err := q.Take(a.ID, lease, LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("the close was not taken: %v", err)
	}
	endJobOf(t, q, a, att)
	if st, why := jobState(t, q, held.ID); st != Failed || why != ClosedBeforeStart {
		t.Fatalf("the held turn right after the close's end: %s %q, want failed with %q", st, why, ClosedBeforeStart)
	}
	again, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Workspace: ws, Session: ids.SessionID(session), Prompt: "again"}, Links{})
	if err != nil {
		t.Fatal(err)
	}
	if again.Links.Steer != "" {
		t.Fatalf("the turn sent right after the close's end is a steer of the held one (%s)", again.Links.Steer)
	}
	beat(true)
	if j, ok := takeLane(t, q, a, LaneInteractive); !ok || j.ID != again.ID {
		t.Fatalf("taken once space returned: %v %q, want %s", ok, j.ID, again.ID)
	}
}

// A turn made after the close is not ended by it, and runs once space
// returns.
func TestTurnAfterCloseRunsWhenSpaceReturns(t *testing.T) {
	q, a, ws, session, held, beat := heldWorkspace(t)
	if _, _, err := q.CloseWorkspace(DefaultTeam, ws, conA, nil); err != nil {
		t.Fatal(err)
	}
	after := wsTurn(t, q, string(ws), session, "", false)
	_, att, ok, _, err := q.Take(a.ID, lease, LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("the close was not taken: %v", err)
	}
	endJobOf(t, q, a, att)
	if st, _ := jobState(t, q, held.ID); st != Failed {
		t.Fatalf("the held turn: %s, want failed", st)
	}
	if st, _ := jobState(t, q, after.ID); st != Queued {
		t.Fatalf("the turn made after the close: %s, want queued", st)
	}
	if j, ok := takeLane(t, q, a, LaneInteractive); ok {
		t.Fatalf("taken while the disk is full: %s", j.ID)
	}
	beat(true)
	if j, ok := takeLane(t, q, a, LaneInteractive); !ok || j.ID != after.ID {
		t.Fatalf("taken once space returned: %v %q, want %s", ok, j.ID, after.ID)
	}
}

// A close that failed fails no turn: the held turn stays queued.
func TestFailedCloseFailsNoTurn(t *testing.T) {
	q, a, ws, _, held, _ := heldWorkspace(t)
	if _, _, err := q.CloseWorkspace(DefaultTeam, ws, conA, nil); err != nil {
		t.Fatal(err)
	}
	_, att, ok, _, err := q.Take(a.ID, lease, LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("the close was not taken: %v", err)
	}
	if _, _, err := q.Start(a.ID, att.ID, att.Number, lease); err != nil {
		t.Fatal(err)
	}
	if _, err := q.End(a.ID, att.ID, att.Number, Finish{Status: Failed, Reason: ReasonSetup}); err != nil {
		t.Fatal(err)
	}
	if st, _ := jobState(t, q, held.ID); st != Queued {
		t.Fatalf("the held turn after a failed close: %s, want queued", st)
	}
}

// A put-away that kept the copy fails no turn.
func TestKeptPutAwayFailsNoTurn(t *testing.T) {
	q, _, ws, _, held, _ := heldWorkspace(t)
	pa, _, err := q.create(DefaultTeam, KindPutAway, "", Spec{Workspace: ws}, Links{}, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := q.now()
	if _, err := q.db.Exec(`UPDATE jobs SET state = ?, result = ?, ended = ? WHERE id = ?`,
		Finished, `{"kept":"work is still unapplied"}`, nanos(now), pa.ID); err != nil {
		t.Fatal(err)
	}
	if err := q.tx(func(tx *sql.Tx) error { return endClosedTx(tx, pa, now) }); err != nil {
		t.Fatal(err)
	}
	if st, _ := jobState(t, q, held.ID); st != Queued {
		t.Fatalf("the held turn after a kept put-away: %s, want queued", st)
	}
}
