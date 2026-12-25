package jobs

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/workspace"
)

const (
	migCon = "con_aaaaaaaaaaaaaaaa"
	migRef = "fld_0123456789abcdef"
)

func cs(c byte) string { return strings.Repeat(string(c), 64) }

// migEnv is a queue and a record as a control before 0.6.6 left them: the
// test ends jobs with the queue alone (old), then writes the outcome events in
// the shape the older finisher wrote them, or none.
type migEnv struct {
	t  *testing.T
	q  *queue.Queue
	st *store.Store
	r  queue.Runner
}

func newMigEnv(t *testing.T) *migEnv {
	return newMigEnvClock(t, nil)
}

func newMigEnvClock(t *testing.T, now func() time.Time) *migEnv {
	t.Helper()
	dir := t.TempDir()
	q, err := openQueue(filepath.Join(dir, "jobs.db"), now, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	st, err := store.Open(filepath.Join(dir, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	q.ReadAppliedWith(st.Applied)
	r, err := q.RegisterRunner(queue.DefaultTeam, "r", []string{"agent:claude"}, queue.HashToken(queue.NewID("tok_")), &queue.Capabilities{Wall: &queue.WallReport{Engine: "srt", Levels: []string{queue.WallCopy}, InPlace: true}, Machine: migCon})
	if err != nil {
		t.Fatal(err)
	}
	return &migEnv{t: t, q: q, st: st, r: r}
}

// take takes and starts the next job (a folder job with folder).
func (e *migEnv) take(folder bool) (queue.Job, queue.Attempt) {
	e.t.Helper()
	j, a, ok, _, err := e.q.Take(e.r.ID, time.Minute, laneOf(folder))
	if err != nil || !ok {
		e.t.Fatalf("take: %v %v", ok, err)
	}
	if _, _, err := e.q.Start(e.r.ID, a.ID, a.Number, time.Minute); err != nil {
		e.t.Fatal(err)
	}
	return j, a
}

// oldEnd ends the next job with the queue alone, as before 0.6.6, and returns it.
func (e *migEnv) oldEnd(folder bool, f queue.Finish) queue.Job {
	e.t.Helper()
	j, a := e.take(folder)
	if j.Spec.Session == "" && j.Kind == queue.KindTurn {
		f.Session, f.Workspace = j.Session, &queue.Workspace{Kind: queue.WorkspaceCopy, Space: j.ID}
	}
	done, err := e.q.End(e.r.ID, a.ID, a.Number, f)
	if err != nil {
		e.t.Fatal(err)
	}
	return done
}

func (e *migEnv) append(ev event.Event) {
	e.t.Helper()
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC()
	}
	if _, err := e.st.AppendOnce(ev); err != nil {
		e.t.Fatal(err)
	}
}

// oldTurn ends a turn of the workspace (first, when session is empty) with
// changeset c and checkpoint cp, and writes its turn.started and, unless
// pre05, the turn.changed an older finisher wrote: no changeset in it.
func (e *migEnv) oldTurn(session ids.SessionID, c, cp string, pre05 bool) queue.Job {
	e.t.Helper()
	spec := queue.Spec{Harness: "claude", Session: session, Prompt: "next"}
	if session == "" {
		spec = queue.Spec{Harness: "claude", FolderRef: migRef, Machine: migCon, Isolate: true, Prompt: "hi"}
	}
	if _, _, err := e.q.CreateTurnLinked(queue.DefaultTeam, "", spec, queue.Links{}, queue.Limits{}, nil); err != nil {
		e.t.Fatal(err)
	}
	res := queue.Result{Changeset: c, Checkpoint: cp}
	if pre05 { // before 0.5 the job kept its changes, and the record had none
		res = queue.Result{Changeset: c, Changes: &workspace.Changes{Kind: workspace.KindSnapshot, From: "base", To: cp, Files: []workspace.Change{}}}
	}
	b, _ := json.Marshal(res)
	j := e.oldEnd(false, queue.Finish{Status: queue.Finished, Result: b})
	e.append(event.Event{ID: "ts_" + j.Turn, Kind: event.TurnStarted, Session: j.Session, Turn: j.Turn, Text: "hi", Harness: "claude"})
	if !pre05 {
		e.append(event.Event{ID: changedID(j), Kind: event.TurnChanged, Session: j.Session, Turn: j.Turn,
			Changes: &event.TurnChanges{Isolated: true, From: "base", To: cp, Files: []event.ChangedFile{}}})
	}
	return j
}

// Without a record the queue cannot say what is applied, and says so rather
// than answering from its job rows.
func TestQueueWithoutRecordRefuses(t *testing.T) {
	q, err := openQueue(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	if _, _, _, err := q.AppliableCursor(queue.DefaultTeam, "ws_x"); !errors.Is(err, queue.ErrNoRecord) {
		t.Fatalf("%v", err)
	}
}

// Codex's P1s on the second round (2026-11-24). A turn whose finish names its
// changeset but carries no file list is recorded all the same, so it stays
// appliable. And an apply cancelled before it ran has no outcome.
func TestChangesetOnlyTurnAndCancelledApply(t *testing.T) {
	e := newMigEnv(t)
	if _, _, err := e.q.CreateTurnLinked(queue.DefaultTeam, "", queue.Spec{Harness: "claude", FolderRef: migRef, Machine: migCon,
		Isolate: true, Prompt: "hi"}, queue.Links{}, queue.Limits{}, nil); err != nil {
		t.Fatal(err)
	}
	j, a := e.take(false)
	ws := ids.WorkspaceID(j.Session)
	e.append(event.Event{ID: "ts_" + j.Turn, Kind: event.TurnStarted, Session: j.Session, Turn: j.Turn, Text: "hi", Harness: "claude"})
	if _, err := EndAs(e.st, e.q, e.r.ID, a.ID, a.Number, j, queue.Finish{Status: queue.Finished, Session: j.Session,
		Workspace: &queue.Workspace{Kind: queue.WorkspaceCopy, Space: j.ID},
		Result:    []byte(`{"changeset":"` + cs('1') + `","checkpoint":"cp1"}`)}); err != nil {
		t.Fatal(err)
	}
	if turn, _, ok, err := e.q.AppliableCursor(queue.DefaultTeam, ws); err != nil || !ok || turn != j.Turn {
		t.Fatalf("a changeset-only turn: %q %v %v", turn, ok, err)
	}
	// It sent no file list, and the record holds none: not an empty one, which
	// would say no file changed (Codex, round 3).
	ended, err := e.q.Get(queue.DefaultTeam, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if c, err := Changes(e.st, ended); err != nil || c != nil {
		t.Fatalf("changes of a changeset-only turn: %+v %v, want none", c, err)
	}
	aj, created, err := e.q.Apply(queue.DefaultTeam, j.Turn)
	if err != nil || !created || aj.Spec.ApplyTo != cs('1') {
		t.Fatalf("apply: to %q %v %v", aj.Spec.ApplyTo, created, err)
	}
	if _, err := e.q.Cancel(queue.DefaultTeam, aj.ID); err != nil {
		t.Fatal(err)
	}
}
