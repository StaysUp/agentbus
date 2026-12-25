package jobs

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// lifeRig is control's record, queue, settings and agents on one test clock,
// with the lifecycle over them.
type lifeRig struct {
	t     *testing.T
	st    *store.Store
	q     *queue.Queue
	db    *settings.DB
	saved *agents.Store
	life  *Lifecycle
	now   atomic.Int64
	seq   int
}

func newLifeRig(t *testing.T) *lifeRig {
	t.Helper()
	l := &lifeRig{t: t}
	l.now.Store(time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC).UnixNano())
	var err error
	if l.st, err = store.Open(filepath.Join(t.TempDir(), "events.db")); err != nil {
		t.Fatal(err)
	}
	if l.q, err = openQueue(filepath.Join(t.TempDir(), "jobs.db"), l.clock, "own_0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	if l.db, err = settings.OpenDB(filepath.Join(t.TempDir(), settings.DBFile), nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.q.Close(); l.db.Close(); l.st.Close() })
	l.db.SetSink(func(c settings.Change) error {
		_, err := l.st.AppendOnce(event.Event{ID: c.ID, Kind: event.SettingsChanged, Time: c.Time, Setting: c.Setting, Keys: c.Keys})
		return err
	}, t.Logf)
	if l.saved, err = agents.Open(l.q, event.Owner{Kind: event.OwnerPerson, ID: "o_test"}, l.clock); err != nil {
		t.Fatal(err)
	}
	if _, err := New(Config{Queue: l.q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, Record: l.st, Settings: l.db, Agents: l.saved}); err != nil {
		t.Fatal(err)
	}
	l.life = &Lifecycle{Queue: l.q, Record: l.st, Logf: t.Logf}
	return l
}

func (l *lifeRig) clock() time.Time     { return time.Unix(0, l.now.Load()).UTC() }
func (l *lifeRig) pass(d time.Duration) { l.now.Add(int64(d)) }

func (l *lifeRig) append(e event.Event) event.Event {
	l.t.Helper()
	l.seq++
	if e.ID == "" {
		e.ID = queue.NewID("evt_")
	}
	e.Time = l.clock()
	out, _, err := l.st.Append(e)
	if err != nil {
		l.t.Fatal(err)
	}
	return out
}

// catchUp writes what the queue owes the record, then queues what the record's
// decisions remove, as control's tick does.
func (l *lifeRig) catchUp() {
	l.t.Helper()
	if _, err := RecordDue(l.q, l.st, nil); err != nil {
		l.t.Fatal(err)
	}
	if err := l.life.CatchUp(); err != nil {
		l.t.Fatal(err)
	}
}

// machine is a runner of a machine of its own.
func (l *lifeRig) machine() queue.Runner {
	l.t.Helper()
	r, err := l.q.RegisterRunner(queue.DefaultTeam, "r", nil, queue.HashToken(queue.NewID("tok_")),
		&queue.Capabilities{Wall: &queue.WallReport{Engine: "srt", Levels: []string{queue.WallCopy}, InPlace: true}, Machine: queue.NewID("con_")})
	if err != nil {
		l.t.Fatal(err)
	}
	return r
}

const lifeRef = "fld_0123456789abcdef"

// workspace makes a Copy workspace on r's machine; session one in ws.
func (l *lifeRig) workspace(r queue.Runner) ids.WorkspaceID {
	yes := true
	ws := queue.NewID("ws_")
	l.append(event.Event{ID: "wc_" + ws, Kind: event.WorkspaceCreated, Workspace: ws, Sandbox: &yes, FolderRef: lifeRef, Machine: r.MachineID()})
	return ids.WorkspaceID(ws)
}

func (l *lifeRig) session(ws ids.WorkspaceID) string {
	s := queue.NewID("s_")
	l.append(event.Event{ID: "sc_" + s, Kind: event.SessionCreated, Session: s, Workspace: string(ws)})
	return s
}

// turn queues a turn of session in ws on r's machine.
func (l *lifeRig) turn(r queue.Runner, ws ids.WorkspaceID, session string, more ...func(*queue.Spec)) queue.Job {
	l.t.Helper()
	sp := queue.Spec{Harness: "claude", FolderRef: lifeRef, Machine: r.MachineID(), Isolate: true, Workspace: ws, Session: ids.SessionID(session), Prompt: "hi"}
	for _, f := range more {
		f(&sp)
	}
	j, _, err := l.q.Create(queue.DefaultTeam, queue.KindTurn, "", sp, queue.Links{})
	if err != nil {
		l.t.Fatal(err)
	}
	return j
}

// take is r's next job, started; its kind is "" when there is none.
func (l *lifeRig) take(r queue.Runner) (queue.Job, queue.Attempt) {
	l.t.Helper()
	j, a, ok, _, err := l.q.Take(r.ID, time.Minute, queue.LaneInteractive)
	if err != nil {
		l.t.Fatal(err)
	}
	if ok {
		if _, _, err := l.q.Start(r.ID, a.ID, a.Number, time.Minute); err != nil {
			l.t.Fatal(err)
		}
	}
	return j, a
}

// end ends j as its runner would, with its events in the record.
func (l *lifeRig) end(r queue.Runner, j queue.Job, a queue.Attempt, res queue.Result) {
	l.t.Helper()
	f := queue.Finish{Status: queue.Finished}
	if j.Kind == queue.KindTurn {
		l.append(event.Event{Kind: event.TurnStarted, Session: j.Session, Turn: j.Turn, Workspace: string(j.Spec.Workspace)})
		f.Session, f.Workspace = j.Session, &queue.Workspace{Kind: queue.WorkspaceCopy, Space: string(j.Spec.Workspace)}
	}
	b, _ := json.Marshal(res)
	f.Result = b
	if _, err := EndAs(l.st, l.q, r.ID, a.ID, a.Number, j, f); err != nil {
		l.t.Fatal(err)
	}
}

// ran queues, takes and ends one turn.
func (l *lifeRig) ran(r queue.Runner, ws ids.WorkspaceID, session string, more ...func(*queue.Spec)) {
	l.t.Helper()
	want := l.turn(r, ws, session, more...)
	j, a := l.take(r)
	if j.ID != want.ID {
		l.t.Fatalf("took %s %s, want the turn %s", j.Kind, j.ID, want.ID)
	}
	l.end(r, j, a, queue.Result{})
}

// remove removes session and what is below it, as the API does.
func (l *lifeRig) remove(session string) event.Event {
	l.t.Helper()
	tree, err := l.st.Tree(session)
	if err != nil {
		l.t.Fatal(err)
	}
	if err := l.life.Change(func() error { return l.st.RemoveSession(session, tree, nil, l.clock()) }); err != nil {
		l.t.Fatal(err)
	}
	for _, e := range l.events(event.SessionRemoved) {
		if e.Session == session {
			return e
		}
	}
	l.t.Fatal("no session.removed")
	return event.Event{}
}

// removals are the remove jobs queued so far, oldest first.
func (l *lifeRig) removals() []queue.Job {
	l.t.Helper()
	all, err := l.q.List(queue.DefaultTeam, queue.Filter{}, 1000)
	if err != nil {
		l.t.Fatal(err)
	}
	var out []queue.Job
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].Kind == queue.KindRemove {
			out = append(out, all[i])
		}
	}
	return out
}

func (l *lifeRig) events(kind event.Kind) []event.Event {
	l.t.Helper()
	recs, err := l.st.After(0, store.Filter{}, 1000)
	if err != nil {
		l.t.Fatal(err)
	}
	var out []event.Event
	for _, r := range recs {
		var e event.Event
		if r.Kind == kind && json.Unmarshal(r.Data, &e) == nil {
			out = append(out, e)
		}
	}
	return out
}

// A removal withdraws the queued turn, stops the running one, and queues one
// removal of files behind it. Nothing runs in the session again, and the record
// names what went, by which decision.
func TestRemovalStopsTheWorkThenTakesTheFiles(t *testing.T) {
	l := newLifeRig(t)
	r := l.machine()
	ws := l.workspace(r)
	s := l.session(ws)
	l.ran(r, ws, s)
	running, a := func() (queue.Job, queue.Attempt) { l.turn(r, ws, s); return l.take(r) }()
	// agy takes no note, so this is a turn that waits, not a message.
	queued := l.turn(r, ws, s, func(sp *queue.Spec) { sp.Harness = "agy" })

	rm := l.remove(s)
	if j, err := l.q.Get(queue.DefaultTeam, queued.ID); err != nil || j.State != queue.Cancelled {
		t.Errorf("the queued turn is %s (%v), want it withdrawn", j.State, err)
	}
	if _, stop, err := l.q.Heartbeat(r.ID, a.ID, a.Number, time.Minute); err != nil || !stop {
		t.Errorf("the running turn's runner hears stop %v (%v)", stop, err)
	}
	if j, _ := l.take(r); j.ID != "" {
		t.Fatalf("took %s while a turn runs in the copy", j.Kind)
	}
	if _, _, err := l.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", FolderRef: lifeRef, Machine: r.MachineID(), Isolate: true,
		Workspace: ws, Session: ids.SessionID(s), Prompt: "hi"}, queue.Links{}); !errors.Is(err, queue.ErrSessionRemoved) {
		t.Errorf("a turn sent to a removed session: %v", err)
	}
	l.append(event.Event{Kind: event.TurnStarted, Session: s, Turn: running.Turn, Workspace: string(ws)})
	if _, err := EndAs(l.st, l.q, r.ID, a.ID, a.Number, running, queue.Finish{Status: queue.Cancelled}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := RecordTurnEnds(l.q, l.st, nil, l.clock().Add(time.Hour), 100); err != nil {
		t.Fatal(err)
	}
	ended := map[string]string{}
	for _, e := range l.events(event.TurnEnded) {
		ended[e.Turn] = e.State + " " + e.Error
	}
	for _, turn := range []string{running.Turn, queued.Turn} {
		if ended[turn] != "canceled session removed" {
			t.Errorf("turn.ended of %s says %q", turn, ended[turn])
		}
	}
	j, a := l.take(r)
	d := j.Spec.Remove
	if j.Kind != queue.KindRemove || d == nil || d.Event != rm.ID || d.Seq != rm.Seq || d.Session != s || !d.Copy || d.Why != event.RemovedSession {
		t.Fatalf("took %s %+v, want the removal of %s", j.Kind, d, rm.ID)
	}
	did := queue.RemovedFiles{Home: true, HomeBytes: 10, Copy: true, CopyBytes: 20, Scratch: true, ScratchBytes: 30}
	l.end(r, j, a, queue.Result{CopyGone: true, Removed: &did})
	got := l.events(event.FilesRemoved)
	if len(got) != 1 {
		t.Fatalf("%d files.removed, want 1", len(got))
	}
	e := got[0]
	if m := e.Removed; e.Machine != r.MachineID() || e.Session != s || e.Workspace != string(ws) || m == nil ||
		*m != (event.Removed{Why: event.RemovedSession, Event: rm.ID, Home: true, HomeBytes: 10, Copy: true, CopyBytes: 20, Scratch: true, ScratchBytes: 30}) {
		t.Errorf("files.removed %+v %+v", e, e.Removed)
	}
	if c := l.events(event.WorkspaceClosed); len(c) != 1 || c[0].Workspace != string(ws) || c[0].Removed == nil || c[0].Removed.Event != rm.ID {
		t.Errorf("workspace.closed: %+v", c)
	}
	l.catchUp()
	if n := len(l.removals()); n != 1 {
		t.Errorf("%d removals, want 1", n)
	}
}

// A session below the removed one goes with it, and the copy they share goes
// too: no session outside the removal uses it. Each machine is told once for
// each session.
func TestRemovalTakesTheSessionsBelow(t *testing.T) {
	l := newLifeRig(t)
	r := l.machine()
	ws := l.workspace(r)
	s := l.session(ws)
	l.ran(r, ws, s)
	kid := queue.NewID("s_")
	l.append(event.Event{ID: "sc_" + kid, Kind: event.SessionCreated, Session: kid, Workspace: string(ws), Origin: &event.Origin{Kind: event.OriginAsked, Session: s, Turn: "t_x"}})
	l.ran(r, ws, kid)
	l.remove(s)
	got := map[string]bool{}
	for _, j := range l.removals() {
		got[j.Spec.Remove.Session] = j.Spec.Remove.Copy
	}
	if len(got) != 2 || !got[s] || !got[kid] {
		t.Errorf("removals by session, with the copy: %v, want both with it", got)
	}
}

// A copy two sessions share stays while one of them is there, and the record
// says so; the removed session's own home still goes. It goes once both are
// removed.
func TestRemovalLeavesACopyAnotherSessionUses(t *testing.T) {
	l := newLifeRig(t)
	r := l.machine()
	ws := l.workspace(r)
	one, two := l.session(ws), l.session(ws)
	l.ran(r, ws, one)
	l.ran(r, ws, two)
	l.remove(one)
	j, a := l.take(r)
	if d := j.Spec.Remove; d == nil || d.Session != one || d.Copy || !d.Shared {
		t.Fatalf("the first removal takes %+v, want its home only", d)
	}
	l.end(r, j, a, queue.Result{Removed: &queue.RemovedFiles{Home: true}})
	if e := l.events(event.FilesRemoved)[0]; e.Removed.Copy || e.Removed.Kept != sharedWhy {
		t.Errorf("files.removed of the first: %+v", e.Removed)
	}
	if c := l.events(event.WorkspaceClosed); len(c) != 0 {
		t.Errorf("the shared workspace reads closed: %+v", c)
	}
	l.remove(two)
	if j, _ := l.take(r); j.Spec.Remove == nil || j.Spec.Remove.Session != two || !j.Spec.Remove.Copy {
		t.Errorf("the last removal takes %+v, want the copy too", j.Spec.Remove)
	}
}

// No session is removed by itself, however long it is idle.
func TestIdleSessionIsNeverRemoved(t *testing.T) {
	l := newLifeRig(t)
	r := l.machine()
	ws := l.workspace(r)
	s := l.session(ws)
	l.ran(r, ws, s)
	for range 3 {
		l.life.Tick()
		l.pass(365 * 24 * time.Hour)
	}
	l.life.Tick()
	if n := len(l.events(event.SessionRemoved)); n != 0 || len(l.removals()) != 0 {
		t.Fatalf("three years idle: %d session.removed, %d removals", n, len(l.removals()))
	}
}

// Removing an agent queues its home's removal on every machine a turn of it
// ran on in that home, each once its own turns end, and on no other.
func TestAgentRemovalGoesToEachMachine(t *testing.T) {
	l := newLifeRig(t)
	ag, err := l.saved.Create(agents.Fields{Mode: settings.ModeCopy, Name: "Own", Harness: "claude", Access: agents.Subscription, Home: agents.HomeAgent})
	if err != nil {
		t.Fatal(err)
	}
	in := func(sp *queue.Spec) {
		sp.AgentID, sp.AgentHome, sp.AgentMode = ag.ID, queue.HomeAgent, settings.ModeCopy
	}
	a, b, c := l.machine(), l.machine(), l.machine()
	wa, wb, wc := l.workspace(a), l.workspace(b), l.workspace(c)
	l.ran(a, wa, l.session(wa), in)
	l.ran(b, wb, l.session(wb), in)
	l.ran(c, wc, l.session(wc))
	l.turn(b, wb, l.session(wb), in)
	run, at := l.take(b)
	if err := l.saved.Remove(ag.ID); err != nil {
		t.Fatal(err)
	}
	l.catchUp()
	if rm := l.removals(); len(rm) != 2 {
		t.Fatalf("%d removals, want one for each of two machines", len(rm))
	}
	for _, r := range []queue.Runner{a, b, c} {
		if j, _ := l.take(r); j.ID != "" {
			t.Fatalf("took %s while a turn of the agent runs", j.Kind)
		}
	}
	l.end(b, run, at, queue.Result{})
	for _, r := range []queue.Runner{a, b} {
		j, at := l.take(r)
		if d := j.Spec.Remove; d == nil || d.Agent != ag.ID || d.Session != "" || d.Why != event.RemovedAgentRemoved {
			t.Fatalf("took %s %+v, want the agent's home", j.Kind, d)
		}
		l.end(r, j, at, queue.Result{Removed: &queue.RemovedFiles{Home: true, HomeBytes: 5}})
	}
	if j, _ := l.take(c); j.ID != "" {
		t.Errorf("a machine the agent never ran on took %s", j.Kind)
	}
	got := l.events(event.FilesRemoved)
	if len(got) != 2 || got[0].Session != "" || got[0].Removed.Agent != ag.ID || got[0].Machine == got[1].Machine {
		t.Errorf("files.removed: %+v", got)
	}
}

// The end of an agent's key ends its home as the agent's removal does: a
// revoke of a key above two agents' keys takes both homes, each once, and
// leaves the home of an agent beside them. An agent that is only below the
// revoked key is not removed.
func TestARevokedKeyTakesTheHomesBelowIt(t *testing.T) {
	l := newLifeRig(t)
	r := l.machine()
	k, _, err := l.q.CreateKey(queue.DefaultTeam, "maker", false, policy.Spec{}, "", "h-maker", l.clock())
	if err != nil {
		t.Fatal(err)
	}
	mk := func(as agents.Editor, name string) ids.AgentID {
		ag, err := as.Create(agents.Fields{Mode: settings.ModeCopy, Name: name, Harness: "claude", Access: agents.Subscription, Home: agents.HomeAgent})
		if err != nil {
			t.Fatal(err)
		}
		ws := l.workspace(r)
		l.ran(r, ws, l.session(ws), func(sp *queue.Spec) {
			sp.AgentID, sp.AgentHome, sp.AgentMode = ag.ID, queue.HomeAgent, settings.ModeCopy
		})
		return ag.ID
	}
	one, two := mk(l.saved.As(k.ID, nil), "One"), mk(l.saved.As(k.ID, nil), "Two")
	beside := mk(l.saved.As("", nil), "Beside")
	if _, err := l.q.RevokeKey(queue.DefaultTeam, k.ID, l.clock()); err != nil {
		t.Fatal(err)
	}
	l.catchUp()
	l.catchUp()
	got := map[ids.AgentID]int{}
	for _, j := range l.removals() {
		if j.Spec.Remove.Why != event.RemovedKeyRevoked {
			t.Errorf("why %q, want %q", j.Spec.Remove.Why, event.RemovedKeyRevoked)
		}
		got[j.Spec.Remove.Agent]++
	}
	if len(got) != 2 || got[one] != 1 || got[two] != 1 || got[beside] != 0 {
		t.Errorf("homes to remove: %v, want %s and %s once each", got, one, two)
	}
	for _, id := range []ids.AgentID{one, two, beside} {
		if _, err := l.saved.Get(id); err != nil {
			t.Errorf("%s: %v, want it still saved", id, err)
		}
	}
}

// A machine that goes away in the middle of a removal gets it again: the job
// is never lost with its lease, however long the machine is off.
func TestRemovalWaitsForItsMachine(t *testing.T) {
	l := newLifeRig(t)
	r := l.machine()
	ws := l.workspace(r)
	s := l.session(ws)
	l.ran(r, ws, s)
	l.remove(s)
	first, a := l.take(r)
	l.pass(40 * 24 * time.Hour)
	if _, err := l.q.Sweep(); err != nil {
		t.Fatal(err)
	}
	again, b := l.take(r)
	if again.ID != first.ID || b.ID == a.ID {
		t.Fatalf("took %q after the machine came back, want the removal %q again", again.ID, first.ID)
	}
	// What the first attempt sends now changes nothing.
	if _, err := l.q.End(r.ID, a.ID, a.Number, queue.Finish{Status: queue.Finished}); err == nil {
		t.Error("the lost attempt's finish was taken")
	}
	l.end(r, again, b, queue.Result{Removed: &queue.RemovedFiles{Home: true}})
	if n := len(l.events(event.FilesRemoved)); n != 1 {
		t.Errorf("%d files.removed, want 1", n)
	}
}

// Control stopped after it wrote a removal and before it carried it out: the
// next pass does, once. An old archive removes nothing.
func TestRemovalWithNoJobIsCaughtUp(t *testing.T) {
	l := newLifeRig(t)
	r := l.machine()
	one, two := l.workspace(r), l.workspace(r)
	s1, s2 := l.session(one), l.session(two)
	l.ran(r, one, s1)
	l.ran(r, two, s2)
	waits := l.turn(r, one, s1)
	l.append(event.Event{Kind: event.SessionArchived, Session: s2, Archived: true, ArchiveWhy: "person"})
	l.append(event.Event{Kind: event.SessionRemoved, Session: s1})
	for range 2 {
		if err := l.life.CatchUp(); err != nil {
			t.Fatal(err)
		}
	}
	if rm := l.removals(); len(rm) != 1 || rm[0].Spec.Remove.Session != s1 {
		t.Fatalf("caught up %d removals, want the one of %s", len(rm), s1)
	}
	if j, err := l.q.Get(queue.DefaultTeam, waits.ID); err != nil || j.State != queue.Cancelled {
		t.Errorf("its queued turn is %s (%v), want it withdrawn", j.State, err)
	}
}

// A machine taken off control is never waited for: the record says nothing
// could be removed there.
func TestRemovalOnARemovedMachine(t *testing.T) {
	l := newLifeRig(t)
	r := l.machine()
	before, after := l.workspace(r), l.workspace(r)
	s1, s2 := l.session(before), l.session(after)
	l.ran(r, before, s1)
	l.ran(r, after, s2)
	l.remove(s1)      // queued, and then its machine goes
	l.pass(time.Hour) // off for long enough to be removed
	if err := l.q.RemoveRunner(queue.DefaultTeam, r.MachineID()); err != nil {
		t.Fatal(err)
	}
	if _, err := l.q.Sweep(); err != nil {
		t.Fatal(err)
	}
	if _, err := CloseLostApplies(l.q, l.st); err != nil {
		t.Fatal(err)
	}
	l.remove(s2)
	got := l.events(event.FilesRemoved)
	if len(got) != 2 {
		t.Fatalf("%d files.removed, want one for each session", len(got))
	}
	for _, e := range got {
		if e.Removed.Home || e.Removed.Copy || e.Removed.Error != queue.MachineRemovedWhy || e.Machine != r.MachineID() {
			t.Errorf("files.removed %+v, want why nothing went", e.Removed)
		}
	}
}

// A removal that took the copy and not the home closes the workspace in the
// record, and says both (Agy review, P1).
func TestPartRemovalClosesTheWorkspace(t *testing.T) {
	l := newLifeRig(t)
	r := l.machine()
	ws := l.workspace(r)
	s := l.session(ws)
	l.ran(r, ws, s)
	rm := l.remove(s)
	j, a := l.take(r)
	b, _ := json.Marshal(queue.Result{Refused: "the home could not be removed whole", Status: 500, CopyGone: true, Removed: &queue.RemovedFiles{Copy: true, CopyBytes: 7}})
	if _, err := EndAs(l.st, l.q, r.ID, a.ID, a.Number, j, queue.Finish{Status: queue.Failed, Reason: queue.ReasonSetup, Result: b}); err != nil {
		t.Fatal(err)
	}
	e := l.events(event.FilesRemoved)
	if len(e) != 1 || !e[0].Removed.Copy || e[0].Removed.Home || e[0].Removed.Error == "" {
		t.Fatalf("files.removed: %+v", e)
	}
	if c := l.events(event.WorkspaceClosed); len(c) != 1 || c[0].Removed == nil || c[0].Removed.Event != rm.ID {
		t.Errorf("workspace.closed: %+v, want one by the removal", c)
	}
}

// Only the end of an agent's key removes its home: an edit of the agent does
// not, nor the end of a key that is above no agent's. An agent made and removed
// before the record is read gives one removal, which cites the key's end. A
// session's removal that is the record's very first event is not passed over.
func TestOnlyTheKeysEndRemovesAnAgentsHome(t *testing.T) {
	l := newLifeRig(t)
	r := l.machine()
	first := l.append(event.Event{Kind: event.SessionRemoved, Session: "s_none"})
	if first.Seq != 1 {
		t.Fatalf("the removal is event %d, want the record's first", first.Seq)
	}
	mk := func(name string) agents.Agent {
		ag, err := l.saved.Create(agents.Fields{Mode: settings.ModeCopy, Name: name, Harness: "claude", Access: agents.Subscription, Home: agents.HomeAgent})
		if err != nil {
			t.Fatal(err)
		}
		ws := l.workspace(r)
		l.ran(r, ws, l.session(ws), func(sp *queue.Spec) {
			sp.AgentID, sp.AgentHome, sp.AgentMode = ag.ID, queue.HomeAgent, settings.ModeCopy
		})
		return ag
	}
	kept, gone := mk("Kept"), mk("Short")
	if _, err := l.saved.Update(kept.ID, agents.Fields{Name: "Kept two", Harness: "claude", Access: agents.Subscription}); err != nil {
		t.Fatal(err)
	}
	k, _, err := l.q.CreateKey(queue.DefaultTeam, "script", false, policy.Spec{}, "", "h-script", l.clock())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.q.RevokeKey(queue.DefaultTeam, k.ID, l.clock()); err != nil {
		t.Fatal(err)
	}
	if err := l.saved.Remove(gone.ID); err != nil {
		t.Fatal(err)
	}
	l.catchUp()
	rm := l.removals()
	if len(rm) != 1 || rm[0].Spec.Remove.Agent != gone.ID {
		t.Fatalf("%d removals %+v, want the one of %s", len(rm), rm, gone.ID)
	}
	cited := false
	for _, e := range l.events(event.KeyRevoked) {
		cited = cited || e.ID == rm[0].Spec.Remove.Event && e.KeyID == gone.KeyID && e.AgentID == gone.ID
	}
	if !cited {
		t.Errorf("the removal cites %s, want the end of the agent's key", rm[0].Spec.Remove.Event)
	}
	if at, err := l.st.Cursor(lifecycleCursor(event.SessionRemoved)); err != nil || at != 1 {
		t.Errorf("the removals are read to %d (%v), want 1", at, err)
	}
}

// A session removed while its first turn waits for its folder's check runs
// nothing, so no machine holds anything of it.
func TestRemovalWhileTheFolderIsChecked(t *testing.T) {
	l := newLifeRig(t)
	r := l.machine()
	ws := ids.WorkspaceID(queue.NewID("ws_"))
	s := l.session(ws) // the record has the session, and no workspace.created yet
	l.turn(r, ws, s)
	l.remove(s)
	if j, _ := l.take(r); j.ID != "" || len(l.removals()) != 0 {
		t.Fatalf("took %q, with %d removals; want nothing left", j.Kind, len(l.removals()))
	}
}

// The record closes a workspace only when the removal was asked to take its
// copy: a runner that answers a shared copy gone, to a removal of the home
// only, closes nothing.
func TestHomeOnlyRemovalClosesNoWorkspace(t *testing.T) {
	l := newLifeRig(t)
	r := l.machine()
	ws := l.workspace(r)
	one, two := l.session(ws), l.session(ws)
	l.ran(r, ws, one)
	l.ran(r, ws, two)
	l.remove(one)
	j, a := l.take(r)
	if d := j.Spec.Remove; d == nil || d.Copy || !d.Shared {
		t.Fatalf("the removal takes %+v, want the home only", d)
	}
	l.end(r, j, a, queue.Result{CopyGone: true, Removed: &queue.RemovedFiles{Home: true}})
	if e := l.events(event.FilesRemoved); len(e) != 1 || !e[0].Removed.Home {
		t.Errorf("files.removed: %+v, want the home's", e)
	}
	if c := l.events(event.WorkspaceClosed); len(c) != 0 {
		t.Errorf("the shared workspace reads closed: %+v", c)
	}
	next := l.turn(r, ws, two)
	if j, _ := l.take(r); j.ID != next.ID || j.Workspace == nil || j.Workspace.CopyClosed {
		t.Errorf("the open session's next turn: %s %+v, want its copy as it was", j.ID, j.Workspace)
	}
}
