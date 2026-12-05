package jobs

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/applied"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
	"github.com/staysup/agentbus/workspace"
)

type outcomeEnv struct {
	q   *queue.Queue
	st  *store.Store
	srv *httptest.Server
	tok string
	s   *Server
}

func newOutcomeEnv(t *testing.T) *outcomeEnv {
	t.Helper()
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Queue: q, Token: mainTok, EnrollToken: enrollTok, MaxWait: 200 * time.Millisecond, Record: st})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(func() { srv.Close(); q.Close(); st.Close() })
	startFinisher(t, s)
	return &outcomeEnv{q: q, st: st, srv: srv, tok: enroll(t, srv, 4).Token}
}

// take takes and starts the queue's next job, and answers its attempt's
// path.
func (e *outcomeEnv) take(t *testing.T, kind string) (queue.Job, string) {
	t.Helper()
	var taken TakenWork
	folders := kind == queue.KindApply || kind == queue.KindFolder
	if code := send(t, e.srv, e.tok, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: laneOf(folders)}, &taken); code != 200 || taken.Job.Kind != kind {
		t.Fatalf("take: %d %+v", code, taken.Job)
	}
	base := "/api/v0/runner/attempts/" + taken.Attempt.ID
	if code := send(t, e.srv, e.tok, "POST", base+"/start", AttemptCall{Number: 1}, nil); code != 200 {
		t.Fatalf("start: %d", code)
	}
	return *taken.Job, base
}

func (e *outcomeEnv) finish(t *testing.T, base string, status, reason string, res queue.Result) int {
	t.Helper()
	b, _ := json.Marshal(res)
	return send(t, e.srv, e.tok, "POST", base+"/finish", FinishCall{Number: 1, Status: status, Reason: reason, Result: b}, nil)
}

func (e *outcomeEnv) kinds(t *testing.T, session string) map[event.Kind]int {
	t.Helper()
	recs, err := e.st.After(0, store.Filter{Session: session, Only: true}, 100)
	if err != nil {
		t.Fatal(err)
	}
	out := map[event.Kind]int{}
	for _, r := range recs {
		out[r.Kind]++
	}
	return out
}

// A turn's finish puts what it changed into the record as turn.changed,
// once, and the job keeps only the event's id. The changes read back are
// the ones sent; a runner cannot send a turn.changed of its own.
func TestTurnChangedKeptOnce(t *testing.T) {
	e := newOutcomeEnv(t)
	if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{}); err != nil {
		t.Fatal(err)
	}
	j, base := e.take(t, queue.KindTurn)
	diff := "--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-one\n+two\n"
	changes := &workspace.Changes{Kind: workspace.KindSnapshot, Count: 2, From: "cp1", To: j.Turn, DiffsCut: true, Files: []workspace.Change{
		{Path: "a.txt", Change: "modified", Size: 4, SHA256: "h2", SHA256Before: "h1", Diff: &diff},
		{Path: "img.png", Change: "added", Size: 9000, SHA256: "h3", DiffLeftOut: true}}}
	// A runner's own turn.changed is refused: it is control's.
	forged, _ := json.Marshal(event.Event{ID: changedID(j), Kind: event.TurnChanged, Session: j.Session, Turn: j.Turn,
		Changes: &event.TurnChanges{Count: 99}})
	if code := send(t, e.srv, e.tok, "POST", base+"/record", RecordBatch{Number: 1, Events: []json.RawMessage{forged}}, nil); code != 400 {
		t.Fatalf("a runner's turn.changed: %d", code)
	}
	res := queue.Result{Session: j.Session, Changes: changes, Changeset: "blob1"}
	for range 2 { // the same finish again keeps it once
		if code := e.finish(t, base, queue.Finished, "", res); code != 200 {
			t.Fatalf("finish: %d", code)
		}
	}
	if k := e.kinds(t, j.Session); k[event.TurnChanged] != 1 {
		t.Fatalf("the record holds %v", k)
	}
	j, err := e.q.Get(queue.DefaultTeam, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	kept, _ := queue.ReadResult(j.Result)
	if kept.Changes != nil || kept.ChangesEvent != changedID(j) || kept.Checkpoint != j.Turn || kept.Changeset != "blob1" {
		t.Fatalf("the job keeps %s", j.Result)
	}
	// The event names the turn's changeset and checkpoint apart from its file
	// list (0.6.6): what an apply up to it writes.
	if ev, ok, err := e.st.EventByID(j.Session, j.Turn, changedID(j)); err != nil || !ok || ev.Changeset != "blob1" || ev.Checkpoint != j.Turn {
		t.Fatalf("turn.changed changeset %q checkpoint %q (%v %v)", ev.Changeset, ev.Checkpoint, ok, err)
	}
	got, err := Changes(e.st, j)
	if err != nil || !reflect.DeepEqual(got, EventChanges(changes)) || !got.Isolated || got.Files[0].SHA256Before != "h1" || !got.DiffsCut {
		t.Fatalf("read back %+v, %v", got, err)
	}
	// A job from before 0.5 keeps its changes in its result, read as they are.
	old := queue.Job{Kind: queue.KindTurn, Result: mustJSON(queue.Result{Changes: changes})}
	if got, err := Changes(e.st, old); err != nil || !reflect.DeepEqual(got, EventChanges(changes)) {
		t.Fatalf("an old job: %+v, %v", got, err)
	}
	// A pointer to an event the record lacks is an error, not "no changes".
	lost := j
	lost.Result = mustJSON(queue.Result{ChangesEvent: "evt_tc_none"})
	if _, err := Changes(e.st, lost); err != ErrOutcomeMissing {
		t.Fatalf("a missing event: %v", err)
	}
}

// An apply's finish puts turn.applied into the record: the turns it
// carried, who asked, the result and the refused files. The job keeps only
// the event's id.
func TestTurnAppliedKept(t *testing.T) {
	e := newOutcomeEnv(t)
	by := &queue.By{Kind: event.ByAgent, Session: "s_asker", Turn: "t_asker"}
	links := queue.Links{AppliesTurn: "t_2", AppliesJob: "job_x", AppliesTurns: []string{"t_1", "t_2"}, ApplyBy: by}
	spec := queue.Spec{Session: "s_1", Machine: testConnector, FolderRef: "fld_0123456789abcdef", ApplyTo: "blob2",
		CheckLeft: []queue.LeftFile{{Path: "b.txt", Hash: "h", Update: "u1"}},
		Against:   &applied.Against{Update: "u1", Markers: []string{"u1"}, Left: []applied.LeftFile{{Path: "b.txt", Hash: "h", Update: "u1"}}}}
	if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindApply, "a1", spec, links); err != nil {
		t.Fatal(err)
	}
	e.tok = enrollConnector(t, e.srv)
	j, base := e.take(t, queue.KindApply)
	refused := queue.Result{Refused: "a file in your folder changed", Status: 409,
		Apply: &queue.ApplyResult{Files: []string{}, Conflicts: []queue.ApplyConflict{{Path: "a.txt", Why: "changed since the turn started"}}}}
	if code := e.finish(t, base, queue.Failed, queue.ReasonConflict, refused); code != 200 {
		t.Fatalf("finish: %d", code)
	}
	j, _ = e.q.Get(queue.DefaultTeam, j.ID)
	kept, _ := queue.ReadResult(j.Result)
	if kept.Apply != nil || kept.Refused != "" || kept.AppliedEvent != appliedID(j) {
		t.Fatalf("the job keeps %s", j.Result)
	}
	got, err := Applied(e.st, j)
	// The changesets it went between (0.6.6): the record owns the applied state.
	// What it was planned against: a successful apply resolves only that.
	want := &event.Applied{Turns: []string{"t_1", "t_2"}, From: j.Spec.ApplyFrom, To: j.Spec.ApplyTo, By: &event.By{Kind: event.ByAgent, Session: "s_asker", Turn: "t_asker"},
		Against: j.Spec.Against, Result: "refused", Error: "a file in your folder changed", Conflicts: []event.RefusedFile{{Path: "a.txt", Why: "changed since the turn started"}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("read back %+v, %v", got, err)
	}
	ev, ok, err := e.st.EventByID("s_1", "t_2", appliedID(j))
	if err != nil || !ok || ev.Kind != event.WorkspaceApplied {
		t.Fatalf("turn.applied: %+v %v %v", ev, ok, err)
	}
	// One that applied names its files; one from before 0.5 is read from
	// its result.
	if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindApply, "a2", spec, links); err != nil {
		t.Fatal(err)
	}
	j2, base2 := e.take(t, queue.KindApply)
	if code := e.finish(t, base2, queue.Finished, "", queue.Result{Apply: &queue.ApplyResult{Files: []string{"a.txt"}, Count: 1}}); code != 200 {
		t.Fatalf("finish: %d", code)
	}
	j2, _ = e.q.Get(queue.DefaultTeam, j2.ID)
	if got, err := Applied(e.st, j2); err != nil || got.Result != "applied" || !reflect.DeepEqual(got.Files, []string{"a.txt"}) || got.Count != 1 {
		t.Fatalf("applied: %+v, %v", got, err)
	}
	old := j2
	old.Links = queue.Links{AppliesTurn: "t_2"}
	old.Result = mustJSON(queue.Result{Apply: &queue.ApplyResult{Files: []string{"b.txt"}, Count: 1}})
	if got, err := Applied(e.st, old); err != nil || got.Result != "applied" || got.By != nil || !reflect.DeepEqual(got.Turns, []string{"t_2"}) ||
		!reflect.DeepEqual(got.Files, []string{"b.txt"}) {
		t.Fatalf("an old apply: %+v, %v", got, err)
	}
}

// A folder job's finish puts folder.registered into the record: the reference
// and machine, no path and no session. It is keyed by the reference and
// machine, not the job, so the many folder jobs of one folder record it once.
func TestFolderRegisteredKept(t *testing.T) {
	e := newOutcomeEnv(t)
	if _, _, err := e.q.RegisterFolder(queue.DefaultTeam, queue.FolderRequest{Machine: testConnector, Paths: []string{"/home/user/proj"}}); err != nil {
		t.Fatal(err)
	}
	e.tok = enrollConnector(t, e.srv)
	res := queue.Result{FolderRef: "fld_0123456789abcdef"}
	_, base := e.take(t, queue.KindFolder)
	if code := e.finish(t, base, queue.Finished, "", res); code != 200 {
		t.Fatalf("finish: %d", code)
	}
	// A second workspace types the same folder: another job, the same reference.
	if _, _, err := e.q.RegisterFolder(queue.DefaultTeam, queue.FolderRequest{Machine: testConnector, Paths: []string{"/home/user/proj"}}); err != nil {
		t.Fatal(err)
	}
	_, base2 := e.take(t, queue.KindFolder)
	if code := e.finish(t, base2, queue.Finished, "", res); code != 200 {
		t.Fatalf("finish 2: %d", code)
	}

	recs, err := e.st.After(0, store.Filter{}, 200)
	if err != nil {
		t.Fatal(err)
	}
	var reg []event.Event
	for _, r := range recs {
		var ev event.Event
		if err := json.Unmarshal(r.Data, &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Kind == event.FolderRegistered {
			reg = append(reg, ev)
		}
	}
	if len(reg) != 1 {
		t.Fatalf("folder.registered events: %d, want 1", len(reg))
	}
	if reg[0].FolderRef != "fld_0123456789abcdef" || reg[0].Machine != testConnector || reg[0].Folder != "" || reg[0].Session != "" {
		t.Fatalf("folder.registered: %+v", reg[0])
	}
}

// A folder job that carries a workspace (a POST /api/v0/workspaces on typed
// folders) makes it once its runner registered them: workspace.created under
// the job's own workspace id, each typed folder's reference filled in, in
// order, beside the folder_ref the request named. Its result names the
// workspace. One whose folders turn out to be one folder makes none, and
// its result says why.
func TestFolderJobMakesWorkspace(t *testing.T) {
	e := newOutcomeEnv(t)
	sb := true
	made := event.Event{Sandbox: &sb, IdempotencyKey: "k1", RequestHash: "h1", Folders: []event.WorkspaceFolderEntry{
		{Name: "a"}, {Name: "known", FolderRef: "fld_1111111111111111"}, {Name: "b"}}}
	j, _, err := e.q.RegisterFolder(queue.DefaultTeam, queue.FolderRequest{Machine: testConnector, Paths: []string{"/p/a", "/p/b"}, Make: mustJSON(made)})
	if err != nil {
		t.Fatal(err)
	}
	e.tok = enrollConnector(t, e.srv)
	_, base := e.take(t, queue.KindFolder)
	// The runner also names a workspace, which is control's to name: it is
	// ignored, and the workspace the check promised is still made.
	res := queue.Result{FolderRefs: []string{"fld_aaaaaaaaaaaaaaaa", "fld_bbbbbbbbbbbbbbbb"}, Workspace: "ws_0000000000000000"}
	if code := e.finish(t, base, queue.Finished, "", res); code != 200 {
		t.Fatalf("finish: %d", code)
	}
	ws := queue.WorkspaceOfJob(j.ID)
	got, found, err := e.st.Workspace(ids.WorkspaceID(ws))
	if err != nil || !found {
		t.Fatalf("workspace %s: %v %v", ws, found, err)
	}
	if got.Machine != testConnector || len(got.Folders) != 3 || got.Folders[0].FolderRef != "fld_aaaaaaaaaaaaaaaa" ||
		got.Folders[1].FolderRef != "fld_1111111111111111" || got.Folders[2].FolderRef != "fld_bbbbbbbbbbbbbbbb" || got.Folders[0].Folder != "" {
		t.Fatalf("the workspace made: %+v", got)
	}
	if id, hash, found, err := e.st.CreatedByKey(event.WorkspaceCreated, "$.workspace", "k1"); err != nil || !found || id != ws || hash != "h1" {
		t.Fatalf("by its key: %s %s %v %v", id, hash, found, err)
	}
	ended := waitEnded(t, e.q, j.ID)
	if r, _ := queue.ReadResult(ended.Result); r.Workspace != ws || r.Refused != "" {
		t.Fatalf("result: %s", ended.Result)
	}

	// The two typed folders are one folder on their machine.
	one := event.Event{Sandbox: &sb, Folders: []event.WorkspaceFolderEntry{{Name: "a"}, {Name: "b"}}}
	j2, _, err := e.q.RegisterFolder(queue.DefaultTeam, queue.FolderRequest{Machine: testConnector, Paths: []string{"/p/a", "/p/a/"}, Make: mustJSON(one)})
	if err != nil {
		t.Fatal(err)
	}
	_, base = e.take(t, queue.KindFolder)
	res = queue.Result{FolderRefs: []string{"fld_aaaaaaaaaaaaaaaa", "fld_aaaaaaaaaaaaaaaa"}}
	if code := e.finish(t, base, queue.Finished, "", res); code != 200 {
		t.Fatalf("finish: %d", code)
	}
	ended = waitEnded(t, e.q, j2.ID)
	if r, _ := queue.ReadResult(ended.Result); r.Workspace != "" || r.Refused != "folders names the same folder twice" {
		t.Fatalf("result: %s", ended.Result)
	}
	if _, found, _ := e.st.Workspace(ids.WorkspaceID(queue.WorkspaceOfJob(j2.ID))); found {
		t.Fatal("a workspace of one folder twice was made")
	}
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// enrollConnector enrolls the runner of the machine testConnector, which takes apply
// jobs, and answers its token.
func enrollConnector(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	var e Enrolled
	if code := send(t, srv, enrollTok, "POST", "/api/v0/runner/register", EnrollRequest{Name: "c", Capacity: 2, Protocol: ProtocolVersion,
		Capabilities: &queue.Capabilities{Wall: &queue.WallReport{Engine: "srt", Levels: []string{queue.WallCopy}}, Connector: testConnector}}, &e); code != 201 {
		t.Fatalf("enroll: %d", code)
	}
	return e.Token
}

// failingRecord is a record whose next writes fail: fail of them store
// nothing, after of them store the event and then fail, as a control that
// stops right after the write.
type failingRecord struct {
	*store.Store
	mu          sync.Mutex
	fail, after int
}

func (r *failingRecord) AppendOnce(e event.Event) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail > 0 {
		r.fail--
		return false, errFailingRecord
	}
	if r.after > 0 {
		r.after--
		r.Store.AppendOnce(e)
		return false, errFailingRecord
	}
	return r.Store.AppendOnce(e)
}

func (r *failingRecord) set(fail, after int) {
	r.mu.Lock()
	r.fail, r.after = fail, after
	r.mu.Unlock()
}

func (r *failingRecord) remainingFailures() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.fail
}

var errFailingRecord = errors.New("the record is not written")

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *testClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// newFailingEnv is an outcomeEnv whose record can fail and whose queue
// runs on clock.
func newFailingEnv(t *testing.T) (*outcomeEnv, *failingRecord, *testClock) {
	t.Helper()
	clock := &testClock{t: time.Now().UTC()}
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), clock.now)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	rec := &failingRecord{Store: st}
	s, err := New(Config{Queue: q, Token: mainTok, EnrollToken: enrollTok, MaxWait: 200 * time.Millisecond, Record: rec})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(func() { srv.Close(); q.Close(); st.Close() })
	return &outcomeEnv{q: q, st: st, srv: srv, tok: enroll(t, srv, 4).Token, s: s}, rec, clock
}

// up runs e's finisher, as a control that is running, until the answered
// func stops it (a control that stops) or the test ends.
func (e *outcomeEnv) up(t *testing.T) (down func()) {
	t.Helper()
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { e.s.RunFinisher(stop); close(done) }()
	down = sync.OnceFunc(func() { close(stop); <-done })
	t.Cleanup(down)
	return down
}

// ended waits for job id to end, and answers it.
func (e *outcomeEnv) ended(t *testing.T, id string) queue.Job {
	t.Helper()
	var j queue.Job
	testwait.Until(t, "job "+id+" to end", func() bool {
		var err error
		j, err = e.q.Get(queue.DefaultTeam, id)
		return err == nil && j.Ended != nil
	})
	return j
}

// turnEnded waits for the record to hold turn job j's
// turn.ended, the finisher's last write for it. A turn.ended names no
// session, so it is read by its turn alone.
func (e *outcomeEnv) turnEnded(t *testing.T, j queue.Job) {
	t.Helper()
	testwait.Until(t, "the record to hold turn.ended for job "+j.ID, func() bool {
		_, ok, err := e.st.EventByID("", j.Turn, endedID(j.ID))
		if err != nil {
			t.Fatal(err)
		}
		return ok
	})
}

func turnChanges(to string) *workspace.Changes {
	return &workspace.Changes{Kind: workspace.KindSnapshot, Count: 1, From: "cp1", To: to,
		Files: []workspace.Change{{Path: "a.txt", Change: "added", Size: 1, SHA256: "h1"}}}
}

// The record first, the finish second, for every outcome kind. A finish
// whose outcome write fails, before or after the event is stored, leaves
// the job unfinished, never finished with no outcome. The finish is saved:
// its lease running out meanwhile changes nothing, another finish is
// refused, and once control's record works again (here, after a stop and a
// start) its finisher ends the job, with or without the runner sending the
// finish again. Each event is stored once.
func TestOutcomeBeforeFinish(t *testing.T) {
	for _, kind := range []string{queue.KindTurn, queue.KindApply} {
		for _, stop := range []string{"before the event", "after the event"} {
			for _, by := range []string{"runner sending it again", "start alone"} {
				t.Run(kind+" stopped "+stop+", ended at the "+by, func(t *testing.T) {
					e, rec, clock := newFailingEnv(t)
					down := e.up(t)
					var res queue.Result
					switch kind {
					case queue.KindTurn:
						if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{}); err != nil {
							t.Fatal(err)
						}
						res = queue.Result{Changes: turnChanges("cp2")}
					case queue.KindApply:
						spec := queue.Spec{Session: "s_1", Machine: testConnector, FolderRef: "fld_0123456789abcdef", ApplyTo: "blob2"}
						if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindApply, "a1", spec, queue.Links{AppliesTurn: "t_1"}); err != nil {
							t.Fatal(err)
						}
						e.tok = enrollConnector(t, e.srv)
						res = queue.Result{Apply: &queue.ApplyResult{Files: []string{"a.txt"}, Count: 1}}
					}
					j, base := e.take(t, kind)
					if stop == "before the event" {
						rec.set(1<<30, 0)
					} else {
						rec.set(0, 1<<30)
					}
					if code := e.finish(t, base, queue.Finished, "", res); code != 500 {
						t.Fatalf("finish with the write failing: %d", code)
					}
					if j, _ = e.q.Get(queue.DefaultTeam, j.ID); j.Ended != nil {
						t.Fatalf("the job ended with no outcome in the record: %s %s", j.State, j.Result)
					}
					// The lease runs out while the outcome cannot be written.
					clock.add(time.Hour)
					if _, err := e.q.Sweep(); err != nil {
						t.Fatal(err)
					}
					if j, _ = e.q.Get(queue.DefaultTeam, j.ID); j.Ended != nil {
						t.Fatalf("a saved finish's job expired: %s %s", j.State, j.Reason)
					}
					other := res
					other.Error = "another"
					if code := e.finish(t, base, queue.Finished, "", other); code != 409 {
						t.Fatalf("another finish: %d", code)
					}
					down() // control stops; when it starts, its record works
					rec.set(0, 0)
					e.up(t)
					switch by {
					case "runner sending it again":
						if code := e.finish(t, base, queue.Finished, "", res); code != 200 {
							t.Fatalf("the same finish again: %d", code)
						}
					}
					j = e.ended(t, j.ID)
					if j.State != queue.Finished {
						t.Fatalf("job %s %s", j.State, j.Reason)
					}
					switch kind {
					case queue.KindTurn:
						// The finisher writes turn.ended after the job's end
						// (endAccepted), so the job can read as ended before
						// it. Wait for it: a failure armed below is for the
						// finish sent after, not for the finisher's last write.
						e.turnEnded(t, j)
						if c, err := Changes(e.st, j); err != nil || c == nil || c.Count != 1 {
							t.Fatalf("changes %+v %v", c, err)
						}
						if k := e.kinds(t, j.Session); k[event.TurnChanged] != 1 {
							t.Fatalf("the record holds %v", k)
						}
					case queue.KindApply:
						if a, err := Applied(e.st, j); err != nil || a == nil || a.Result != "applied" {
							t.Fatalf("applied %+v %v", a, err)
						}
						if k := e.kinds(t, "s_1"); k[event.WorkspaceApplied] != 1 {
							t.Fatalf("the record holds %v", k)
						}
					}
					// A finish of a job already finished writes nothing.
					rec.set(1, 0)
					code := e.finish(t, base, queue.Finished, "", res)
					if left := rec.remainingFailures(); code != 200 || left != 1 {
						t.Fatalf("a finish already accepted: %d, writes %d", code, 1-left)
					}
				})
			}
		}
	}
}

// A turn's finish saved before control stopped, and the runner sending it
// again just as control starts: the start's finisher and the finish route
// meet on the same saved finish. Only the finisher ends it, from the saved
// finish, so the turn's turn.changed is kept once. 50 rounds.
func TestRestartAndFinishRouteRace(t *testing.T) {
	e, _, _ := newFailingEnv(t)
	for i := range 50 {
		if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{}); err != nil {
			t.Fatal(err)
		}
		j, base := e.take(t, queue.KindTurn)
		res, _ := json.Marshal(queue.Result{Changes: turnChanges(fmt.Sprintf("cp_%d", i))})
		call := FinishCall{Number: 1, Status: queue.Finished, Result: res}
		// Saved before the stop: what the route did then.
		held, err := e.q.Get(queue.DefaultTeam, j.ID)
		if err != nil || len(held.Attempts) != 1 {
			t.Fatalf("round %d: %+v %v", i, held.Attempts, err)
		}
		if _, _, err := e.q.Accept(held.Attempts[0].Runner, held.Attempts[0].ID, 1, call.finish()); err != nil {
			t.Fatal(err)
		}
		got := make(chan int, 1)
		go func() { got <- sendQuiet(e.srv, e.tok, base+"/finish", call) }()
		down := e.up(t) // control starts as the finish arrives
		code := <-got
		j = e.ended(t, j.ID)
		down()
		if code != 200 || j.State != queue.Finished {
			t.Fatalf("round %d: finish %d, job %s %s", i, code, j.State, j.Reason)
		}
		if k := e.kinds(t, j.Session); k[event.TurnChanged] != 1 {
			t.Fatalf("round %d: the record holds %v", i, k)
		}
		if kept, _ := queue.ReadResult(j.Result); kept.ChangesEvent != changedID(j) || kept.Changes != nil {
			t.Fatalf("round %d: the job keeps %s", i, j.Result)
		}
	}
}

// Two different finishes of one attempt sent at once: one is the job's,
// the other is refused, and the record's turn.changed is the one the job
// kept, never the refused one's.
func TestRacingFinishes(t *testing.T) {
	e, _, _ := newFailingEnv(t)
	e.up(t)
	for i := range 20 {
		if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{}); err != nil {
			t.Fatal(err)
		}
		j, base := e.take(t, queue.KindTurn)
		codes := make([]int, 2)
		var wg sync.WaitGroup
		for k, to := range []string{"cp_A", "cp_B"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				b, _ := json.Marshal(queue.Result{Changes: turnChanges(to)})
				codes[k] = sendQuiet(e.srv, e.tok, base+"/finish", FinishCall{Number: 1, Status: queue.Finished, Result: b})
			}()
		}
		wg.Wait()
		if !(codes[0] == 200 && codes[1] == 409 || codes[0] == 409 && codes[1] == 200) {
			t.Fatalf("round %d: answers %v, want one 200 and one 409", i, codes)
		}
		j, _ = e.q.Get(queue.DefaultTeam, j.ID)
		kept, _ := queue.ReadResult(j.Result)
		c, err := Changes(e.st, j)
		if err != nil || c == nil || c.To != kept.Checkpoint {
			t.Fatalf("round %d: the job kept %s, the record holds %+v (%v)", i, kept.Checkpoint, c, err)
		}
		if k := e.kinds(t, j.Session); k[event.TurnChanged] != 1 {
			t.Fatalf("round %d: the record holds %v", i, k)
		}
	}
}

// A reader that polls a job while it finishes never sees it ended without
// its outcome in the record.
func TestNoFinishedJobWithoutOutcome(t *testing.T) {
	e, _, _ := newFailingEnv(t)
	e.up(t)
	for i := range 20 {
		if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{}); err != nil {
			t.Fatal(err)
		}
		j, base := e.take(t, queue.KindTurn)
		stop, seen := make(chan struct{}), make(chan error, 1)
		go func() {
			for {
				select {
				case <-stop:
					seen <- nil
					return
				default:
				}
				got, err := e.q.Get(queue.DefaultTeam, j.ID)
				if err == nil && got.Ended != nil {
					if c, err := Changes(e.st, got); err != nil || c == nil {
						seen <- fmt.Errorf("round %d: ended with no outcome: %v", i, err)
						return
					}
				}
			}
		}()
		if code := e.finish(t, base, queue.Finished, "", queue.Result{Changes: turnChanges("cp2")}); code != 200 {
			t.Fatalf("finish: %d", code)
		}
		close(stop)
		if err := <-seen; err != nil {
			t.Fatal(err)
		}
	}
}

// sendQuiet posts body to path as send does, from any goroutine: it
// answers the status, or 0 when the call fails.
func sendQuiet(srv *httptest.Server, tok, path string, body any) int {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", srv.URL+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	resp.Body.Close()
	return resp.StatusCode
}

// startFinisher runs s's finisher until the test ends, stopped before the
// queue and the record close.
func startFinisher(t *testing.T, s *Server) {
	t.Helper()
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { s.RunFinisher(stop); close(done) }()
	t.Cleanup(func() { close(stop); <-done })
}

// The snapshot route is retired (0.5.1): no runner of 0.5 asks for one, so
// an attempt's snapshot request is not a route.
func TestSnapshotRouteRetired(t *testing.T) {
	e := newOutcomeEnv(t)
	if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{}); err != nil {
		t.Fatal(err)
	}
	_, base := e.take(t, queue.KindTurn)
	if code := send(t, e.srv, e.tok, "POST", base+"/snapshot", AttemptCall{Number: 1}, nil); code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
		t.Fatalf("snapshot: %d, want no route", code)
	}
}

// A turn's own update goes into the record with the paths its write left
// as they were, so the applied state holds them for the next apply (review
// t_684236f439a9624e P1).
func TestTurnUpdateKeepsWhatItLeft(t *testing.T) {
	e := newOutcomeEnv(t)
	if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{}); err != nil {
		t.Fatal(err)
	}
	j, base := e.take(t, queue.KindTurn)
	left := []queue.LeftFile{{Path: "a.txt", Hash: "h"}, {Path: "cache"}}
	res := queue.Result{Session: j.Session, Changeset: "blob1", Changes: &workspace.Changes{Kind: workspace.KindSnapshot, From: "cp1", To: j.Turn},
		Updates: []queue.UpdateResult{{From: "blobT", To: "blobM", TheirsCheckpoint: "u.theirs", MergedCheckpoint: "u",
			Unresolved: []string{"a.txt", "cache"}, Left: left}}}
	// An earlier turn of the workspace, not applied: the update folds it.
	for _, ev := range []event.Event{{ID: "evt_ts_earlier", Kind: event.TurnStarted, Session: j.Session, Turn: "t_earlier"},
		{ID: "evt_tc_earlier", Kind: event.TurnChanged, Session: j.Session, Turn: "t_earlier", Changeset: "blob0", Checkpoint: "cp0"}} {
		if _, err := e.st.AppendOnce(ev); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := json.Marshal(res)
	if code := send(t, e.srv, e.tok, "POST", base+"/finish", FinishCall{Number: 1, Status: queue.Finished, Result: b}, nil); code != 200 {
		t.Fatalf("finish: %d", code)
	}
	// The job ended (its first pass is TestTurnUpdateFoldEndsInOnePass).
	if ended := waitEnded(t, e.q, j.ID); ended.State != queue.Finished {
		t.Fatalf("the job is %q, want finished", ended.State)
	}
	st, err := e.st.Applied(queue.CopyKey(j.Spec.Workspace, j.Session))
	// Each path the fold keeps names the update that left it.
	left = []queue.LeftFile{{Path: "a.txt", Hash: "h", Update: "u"}, {Path: "cache", Update: "u"}}
	if err != nil || !st.Markers || !reflect.DeepEqual(st.Left, left) || st.Update == nil || st.Update.From != "blobT" {
		t.Fatalf("the applied state: markers %v left %+v update %+v (%v), want %+v", st.Markers, st.Left, st.Update, err, left)
	}
	if ev, ok, err := e.st.EventByID(j.Session, j.Turn, turnUpdateID(j, 0)); err != nil || !ok || len(ev.Updated.FoldedTurns) != 1 || ev.Updated.FoldedTurns[0] != "t_earlier" {
		t.Fatalf("the update's event: %+v (%v %v), want t_earlier folded", ev.Updated, ok, err)
	}
}

// waitEnded waits for the finisher to end job id, and answers it as it then
// is.
func waitEnded(t *testing.T, q *queue.Queue, id string) queue.Job {
	t.Helper()
	var j queue.Job
	testwait.Until(t, "the finisher to end job "+id, func() bool {
		var err error
		j, err = q.Get(queue.DefaultTeam, id)
		if err != nil {
			t.Fatal(err)
		}
		return j.Ended != nil
	})
	return j
}

// A workspace of two typed folders whose runner answered one reference is
// refused, never made with a folder that has no reference (CodeRabbit,
// 2026-12-03): every typed folder needs its own.
func TestMadeWorkspaceNeedsEveryReference(t *testing.T) {
	two := event.Event{Folders: []event.WorkspaceFolderEntry{{Name: "a"}, {Name: "b"}}}
	j := queue.Job{ID: "job_0123456789abcdef", Spec: queue.Spec{Machine: "con_0123456789abcdef"}}
	if e, refused := madeWorkspace(two, []string{"fld_0123456789abcdef"}, j, time.Now()); refused == "" {
		t.Fatalf("made with too few references: %+v", e.Folders)
	}
	if _, refused := madeWorkspace(two, []string{"fld_0123456789abcdef", "fld_fedcba9876543210"}, j, time.Now()); refused != "" {
		t.Fatalf("refused with every reference: %s", refused)
	}
	if _, refused := madeWorkspace(event.Event{}, nil, j, time.Now()); refused == "" {
		t.Fatal("made with no folder")
	}
}

// A turn ending changes_not_kept records its outcome atomically on turn.changed
// before q.End commits, without waiting for post-End turn.ended (finisher.go:259),
// and stays immune to out-of-order RecordTurnEnds backfill.
func TestTurnChangesNotKeptRecordedAtomically(t *testing.T) {
	dir := t.TempDir()
	q, err := queue.Open(filepath.Join(dir, "jobs.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	stStore, err := store.Open(filepath.Join(dir, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer stStore.Close()
	q.ReadAppliedWith(stStore.Applied)

	const (
		con = "con_test"
		ref = "fld_0123456789abcdef"
	)
	r, err := q.RegisterRunner(queue.DefaultTeam, "r", []string{"agent:claude"}, queue.HashToken(queue.NewID("tok_")),
		&queue.Capabilities{Wall: &queue.WallReport{Engine: "srt", Levels: []string{queue.WallCopy}}, Connector: con})
	if err != nil {
		t.Fatal(err)
	}
	first, _, err := q.CreateTurnLinked(queue.DefaultTeam, "", queue.Spec{Harness: "claude", FolderRef: ref, Machine: con, Isolate: true, Prompt: "one"}, queue.Links{}, queue.Limits{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ws := ids.WorkspaceID(first.Session)

	j1, a1, ok, _, err := q.Take(r.ID, time.Minute, queue.LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("take t1: %v %v", ok, err)
	}
	if _, _, err := q.Start(r.ID, a1.ID, a1.Number, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := stStore.AppendOnce(event.Event{ID: "ts_" + j1.Turn, Kind: event.TurnStarted, Session: j1.Session, Turn: j1.Turn}); err != nil {
		t.Fatal(err)
	}
	if _, err := EndAs(stStore, q, r.ID, a1.ID, a1.Number, j1, queue.Finish{Status: queue.Finished, Session: j1.Session,
		Workspace: &queue.Workspace{Kind: queue.WorkspaceCopy, Space: j1.ID},
		Result:    mustJSON(queue.Result{Session: j1.Session, Changeset: "blob1", Checkpoint: "cp1"})}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.Apply(queue.DefaultTeam, j1.Turn); err != nil {
		t.Fatal(err)
	}
	aj, aa, ok, _, err := q.Take(r.ID, time.Minute, laneOf(true))
	if err != nil || !ok {
		t.Fatalf("take apply: %v %v", ok, err)
	}
	if _, _, err := q.Start(r.ID, aa.ID, aa.Number, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := EndAs(stStore, q, r.ID, aa.ID, aa.Number, aj, queue.Finish{Status: queue.Finished,
		Result: mustJSON(queue.Result{Apply: &queue.ApplyResult{Files: []string{"a.txt"}}})}); err != nil {
		t.Fatal(err)
	}

	// Run keepOutcomes + q.End ONLY (no recordTurnEnded / turn.ended in store).
	if _, _, err := q.CreateTurnLinked(queue.DefaultTeam, "", queue.Spec{Harness: "claude", Session: ids.SessionID(j1.Session), Prompt: "two"}, queue.Links{}, queue.Limits{}, nil); err != nil {
		t.Fatal(err)
	}
	j2, a2, ok, _, err := q.Take(r.ID, time.Minute, queue.LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("take t2: %v %v", ok, err)
	}
	if _, _, err := q.Start(r.ID, a2.ID, a2.Number, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := stStore.AppendOnce(event.Event{ID: "ts_" + j2.Turn, Kind: event.TurnStarted, Session: j2.Session, Turn: j2.Turn}); err != nil {
		t.Fatal(err)
	}
	fin2 := queue.Finish{Status: queue.Failed, Reason: "changes_not_kept", Session: j2.Session}
	kept2, err := keepOutcomes(stStore, j2, fin2)
	if err != nil {
		t.Fatal(err)
	}
	fin2.Kept = kept2
	j2End, err := q.End(r.ID, a2.ID, a2.Number, fin2)
	if err != nil {
		t.Fatal(err)
	}
	ev2, ok, err := stStore.EventByID(j2.Session, j2.Turn, changedID(j2))
	if err != nil || !ok || !ev2.ChangesNotKept {
		t.Fatalf("turn.changed before turn.ended: ev=%+v ok=%v err=%v", ev2, ok, err)
	}
	res2, _ := queue.ReadResult(j2End.Result)
	if res2.ChangesEvent != changedID(j2) {
		t.Fatalf("result changes_event = %q, want %q", res2.ChangesEvent, changedID(j2))
	}
	st, err := stStore.Applied(ws)
	if err != nil || !st.Unkept || st.Settled() {
		t.Fatalf("applied before turn.ended: Unkept=%v Settled()=%v err=%v", st.Unkept, st.Settled(), err)
	}
	// Discard sees unkept copy immediately without turn.ended.
	dj, created, err := q.Discard(queue.DefaultTeam, ws, con, nil)
	if err != nil || !created || dj.Spec.Restore != "cp1" {
		t.Fatalf("discard before turn.ended: dj=%+v created=%v err=%v", dj.Spec, created, err)
	}
	da1, datt, ok, _, err := q.Take(r.ID, time.Minute, queue.LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("take discard: %v %v", ok, err)
	}
	if _, _, err := q.Start(r.ID, datt.ID, datt.Number, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := EndAs(stStore, q, r.ID, datt.ID, datt.Number, da1, queue.Finish{Status: queue.Finished}); err != nil {
		t.Fatal(err)
	}
	// Backfilling j2's turn.ended AFTER workspace.discarded must not poison Unkept.
	if _, _, err := RecordTurnEnds(q, stStore, nil, time.Now().Add(time.Hour), 50); err != nil {
		t.Fatal(err)
	}
	if st, err := stStore.Applied(ws); err != nil || st.Unkept || !st.Settled() {
		t.Fatalf("after discard + backfill: Unkept=%v Settled()=%v err=%v", st.Unkept, st.Settled(), err)
	}

	// Publish failure can also send file changes alongside Reason="changes_not_kept" and no Changeset.
	if _, _, err := q.CreateTurnLinked(queue.DefaultTeam, "", queue.Spec{Harness: "claude", Session: ids.SessionID(j1.Session), Prompt: "three"}, queue.Links{}, queue.Limits{}, nil); err != nil {
		t.Fatal(err)
	}
	j3, a3, ok, _, err := q.Take(r.ID, time.Minute, queue.LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("take t3: %v %v", ok, err)
	}
	if _, _, err := q.Start(r.ID, a3.ID, a3.Number, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := stStore.AppendOnce(event.Event{ID: "ts_" + j3.Turn, Kind: event.TurnStarted, Session: j3.Session, Turn: j3.Turn}); err != nil {
		t.Fatal(err)
	}
	if _, err := EndAs(stStore, q, r.ID, a3.ID, a3.Number, j3, queue.Finish{Status: queue.Failed, Reason: "changes_not_kept", Session: j3.Session,
		Result: mustJSON(queue.Result{Session: j3.Session, Changes: &workspace.Changes{Kind: workspace.KindSnapshot, From: "cp1", To: j3.Turn}})}); err != nil {
		t.Fatal(err)
	}
	if st, err := stStore.Applied(ws); err != nil || !st.Unkept || st.Settled() {
		t.Fatalf("after t3 publish failure: Unkept=%v Settled()=%v err=%v", st.Unkept, st.Settled(), err)
	}
	ev3, ok, err := stStore.EventByID(j3.Session, j3.Turn, changedID(j3))
	if err != nil || !ok || !ev3.ChangesNotKept || ev3.Changes == nil || ev3.Changes.To != j3.Turn {
		t.Fatalf("t3 turn.changed: %+v ok=%v err=%v", ev3, ok, err)
	}
}
