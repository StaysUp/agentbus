package queue

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
)

// notUsable is each way a job says, as it is stored, that this version does not run
// it: what releases before 0.7.7 wrote for a copy or a worktree, a field nobody
// knows, a place's row of another kind, and a workspace the record has as no folder.
// Each is the change made to a job, and to what the queue holds beside it.
var notUsable = map[string]struct {
	set string // of the job's spec, as json_set's arguments
	row string // the kind of its workspace's row, "" for none
	rec bool   // the record alone says so
	why string
}{
	"isolate":                 {set: `'$.isolate', json('true')`, why: JobNotKnown},
	"isolate, asked":          {set: `'$.isolate', json('true'), '$.asked', json('true')`, why: JobNotKnown},
	"several folders":         {set: `'$.folders', json('[{"name":"a","ref":"fld_0123456789abcdef"}]')`, why: JobNotKnown},
	"a fork":                  {set: `'$.fork', json('{"workspace":"ws_1","checkpoint":"c"}')`, why: JobNotKnown},
	"a repo":                  {set: `'$.repo', '/r'`, why: JobNotKnown},
	"a repo by reference":     {set: `'$.repo_ref', 'fld_0123456789abcdef'`, why: JobNotKnown},
	"a later release's field": {set: `'$.levitate', json('true')`, why: JobNotKnown},
	"a field of another type": {set: `'$.time_limit', 'soon'`, why: JobNotKnown},
	"a copy's row":            {row: WorkspaceCopy, why: PlaceNotUsable},
	"a worktree's row":        {row: WorkspaceWorktree, why: PlaceNotUsable},
	"a row of another kind":   {row: "levitating", why: PlaceNotUsable},
	"the record alone":        {rec: true, why: PlaceNotUsable},
}

// spoil makes job j what c says.
func spoil(t *testing.T, q *Queue, j Job, name string) {
	t.Helper()
	c := notUsable[name]
	if c.set != "" {
		if _, err := q.db.Exec(`UPDATE jobs SET spec = json_set(spec, `+c.set+`) WHERE id = ?`, j.ID); err != nil {
			t.Fatal(err)
		}
	}
	if c.row != "" {
		setRow(t, q, j, c.row)
	}
	if c.rec {
		ws := CopyKey(j.Spec.Workspace, j.Session)
		q.ReadPlaceWith(func(id ids.WorkspaceID) (bool, error) { return id != ws, nil })
	}
}

// A turn or a command that says, in any of these ways, that this version does not
// run it, is ended by control as it starts: no runner is told to start it, whatever
// runner took it, and one whose lease lapsed is no exception.
func TestStartRefusesWhatThisVersionDoesNotRun(t *testing.T) {
	for name, c := range notUsable {
		for _, kind := range []string{KindTurn, KindExec} {
			t.Run(name+", "+kind, func(t *testing.T) {
				q, clk := open(t)
				r := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA})
				j := makeJob(t, q, Spec{Harness: "claude", AgentID: "claude", FolderRef: refX, Machine: conA, Workspace: "ws_0123456789abcdef"})
				if kind == KindExec {
					if _, err := q.db.Exec(`UPDATE jobs SET kind = 'exec', spec = json_set(spec, '$.command', 'true', '$.command_timeout', 60) WHERE id = ?`, j.ID); err != nil {
						t.Fatal(err)
					}
				}
				spoil(t, q, j, name)
				// Taken once and lost before it started: it is queued again.
				take(t, q, r)
				clk.add(lease + time.Second)
				_, a := take(t, q, r)
				if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); !errors.Is(err, ErrStale) {
					t.Fatalf("its start: %v, want the runner told it is not its to run", err)
				}
				got := get(t, q, j.ID)
				res, _ := ReadResult(got.Result)
				if got.State != Failed || got.Reason != ReasonSetup || got.Ended == nil || res.Refused != c.why || res.Status != 409 {
					t.Errorf("it ended %s %s, %d %q; want it failed at its setup, 409 %q", got.State, got.Reason, res.Status, res.Refused, c.why)
				}
				if InFolder(KindTurn, got.Spec) && c.set != "" {
					t.Error("it reads as a turn in the person's folder")
				}
			})
		}
	}
}

// Nor do its words reach an agent another way: a message this version does not run is
// no note of the turn that runs in its session, neither offered nor claimed, also when
// that turn claimed it before control was updated. It ends refused, as a turn does.
func TestAMessageThisVersionDoesNotRunIsNoNote(t *testing.T) {
	for name, c := range notUsable {
		for _, claimed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, claimed %v", name, claimed), func(t *testing.T) {
				q, _ := open(t)
				j, a, r := running(t, q)
				m := message(t, q, j.Session, steerSpec(j.Session, "and this"), Links{})
				notes, err := q.AttemptNotes(r.ID, a.ID, a.Number)
				if err != nil || len(notes) != 1 {
					t.Fatalf("notes before: %+v %v, want the message", notes, err)
				}
				id := []int64{notes[0].ID}
				if claimed {
					if got, err := q.ClaimNotes(r.ID, a.ID, a.Number, id); err != nil || len(got) != 1 {
						t.Fatalf("claimed before: %v %v", got, err)
					}
				}
				spoil(t, q, m, name)
				if notes, err = q.AttemptNotes(r.ID, a.ID, a.Number); err != nil || len(notes) != 0 {
					t.Errorf("offered %+v %v, want none", notes, err)
				}
				if got, err := q.ClaimNotes(r.ID, a.ID, a.Number, id); err != nil || len(got) != 0 {
					t.Errorf("claimed %v %v, want none", got, err)
				}
				if _, err := q.End(r.ID, a.ID, a.Number, firstEnd(j, Finish{Status: Finished, Result: mustResult(Result{State: "finished"})})); err != nil {
					t.Fatal(err)
				}
				if c.row != "" {
					setRow(t, q, m, c.row) // the end above wrote the row anew
				}
				took, b := take(t, q, r)
				if took.ID != m.ID {
					t.Fatalf("took %s, want the message", took.ID)
				}
				if _, _, err := q.Start(r.ID, b.ID, b.Number, lease); !errors.Is(err, ErrStale) {
					t.Fatalf("its start: %v, want it refused", err)
				}
				got := get(t, q, m.ID)
				if res, _ := ReadResult(got.Result); got.State != Failed || res.Refused != c.why {
					t.Errorf("it ended %s %q, want failed %q", got.State, res.Refused, c.why)
				}
			})
		}
	}
}

// Nor is a new turn made where one would not run: by a message, by a result for the
// session, or to go on with a turn whose vendor could not be reached.
func TestNoTurnIsMadeWhereNoneRuns(t *testing.T) {
	for name, c := range notUsable {
		t.Run(name, func(t *testing.T) {
			q, clk := open(t)
			q.SetRetry(RetryPolicy{First: time.Second, Most: time.Second, Tries: 3})
			r := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA})
			first := makeJob(t, q, Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", FolderRef: refX, Machine: conA})
			clk.add(time.Millisecond) // made after the first, as on a real clock
			work := makeJob(t, q, Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Folder: "/x"})
			on, err := q.RegisterOn(DefaultTeam, OnTurnCompleted, work.Turn, first.Session, "", Maker{})
			if err != nil {
				t.Fatal(err)
			}
			_, a := take(t, q, r)
			if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
				t.Fatal(err)
			}
			spoil(t, q, first, name) // it runs as control is updated
			if _, err := q.End(r.ID, a.ID, a.Number, Finish{Status: Failed, Reason: ReasonAgent, Unreached: true, Session: first.Session, Workspace: ranIn(first), Result: mustResult(Result{State: "failed"})}); err != nil {
				t.Fatal(err)
			}
			if got := get(t, q, first.ID); got.Reason != ReasonUnreachable {
				t.Errorf("the turn ended %s, want it not gone on with", got.Reason)
			}
			runJob(t, q, r, Result{Session: work.Session, State: "finished"})
			if _, err := q.FireOns(DefaultTeam, jobEnded(q), nil, nil, nil); err != nil {
				t.Fatal(err)
			}
			var why string
			if err := q.db.QueryRow(`SELECT error FROM on_fires WHERE on_id = ?`, on.ID).Scan(&why); err != nil || why != c.why {
				t.Errorf("the result for it: %q %v, want %q", why, err, c.why)
			}
			if c.set != "" {
				return // the job alone says so, and nothing of its session
			}
			_, _, err = q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", AgentID: "claude", Session: ids.SessionID(first.Session), FolderRef: refX, Machine: conA, Prompt: "more"}, Links{})
			if got, status := Refused(err); got != c.why || status != 409 {
				t.Errorf("a message: %d %q (%v), want 409 %q", status, got, err, c.why)
			}
		})
	}
}

// A record that cannot be read starts nothing: the runner asks again.
func TestAPlaceThatCannotBeReadStartsNothing(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 1)
	j := job(t, q, "a")
	_, a := take(t, q, r)
	broken := errors.New("the record is away")
	q.ReadPlaceWith(func(ids.WorkspaceID) (bool, error) { return true, broken })
	if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); !errors.Is(err, broken) {
		t.Fatalf("its start: %v", err)
	}
	if got := get(t, q, j.ID); got.State != Taken {
		t.Fatalf("the turn is %s, want it still taken", got.State)
	}
	q.ReadPlaceWith(func(ids.WorkspaceID) (bool, error) { return true, nil })
	if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
		t.Fatalf("asked again: %v", err)
	}
}

// What 0.7.6 and 0.7.7 stored for ordinary work starts as it did: a turn, a command,
// a timer's, an automation's, an asked one, a delivered result and one that goes on
// after its vendor was away, in a folder and in a scratch. The specs are those
// releases' own: taken as each wrote it to the jobs table while its own tests ran
// (2026-12-29), the longest of each sort and one of every field, the prompts cut.
func TestWorkQueuedByTheReleasesBeforeStarts(t *testing.T) {
	f, err := os.Open("testdata/specs_0.7.6_0.7.7.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	n := map[string]int{}
	for lines := bufio.NewScanner(f); lines.Scan(); {
		var c struct {
			Release, What string
			Spec          json.RawMessage
		}
		if err := json.Unmarshal(lines.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		n[c.Release]++
		t.Run(c.Release+" "+c.What, func(t *testing.T) {
			q, _ := open(t)
			var was struct {
				Agent, Machine, Session string
				AgentBox                string `json:"agent_box"`
			}
			if err := json.Unmarshal(c.Spec, &was); err != nil {
				t.Fatal(err)
			}
			r := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: "con_0123456789abcdef", Scratch: true})
			j := makeJob(t, q, Spec{Harness: "claude", AgentID: "claude", Folder: "/x", Session: ids.SessionID(was.Session)})
			// The agent and its key are this queue's; the rest is as it was stored.
			if _, err := q.db.Exec(`UPDATE jobs SET spec = json_set(?, '$.agent_key', ?) WHERE id = ?`, string(c.Spec), j.Spec.AgentKey, j.ID); err != nil {
				t.Fatal(err)
			}
			got, a := take(t, q, r)
			if got.ID != j.ID || got.Spec.NotUsable != "" {
				t.Fatalf("taken: %s, not usable: %q", got.ID, got.Spec.NotUsable)
			}
			if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
				res, _ := ReadResult(get(t, q, j.ID).Result)
				t.Fatalf("its start: %v (%s)", err, res.Refused)
			}
			if want := was.AgentBox != "none"; (WallOf(KindTurn, got.Spec) != "") != want {
				t.Errorf("in the box: %v, want %v", !want, want)
			}
		})
	}
	if n["0.7.6"] < 10 || n["0.7.7"] < 10 {
		t.Fatalf("read %v specs, want those of both releases", n)
	}
}

// Every field a spec has today is one readSpec knows, however it is filled.
func TestEveryFieldOfASpecIsKnown(t *testing.T) {
	var sp Spec
	fill(reflect.ValueOf(&sp).Elem())
	sp.MakeWorkspace, sp.NotUsable = json.RawMessage(`{"a":1}`), ""
	b, err := json.Marshal(sp)
	if err != nil {
		t.Fatal(err)
	}
	if got := readSpec(string(b)); got.NotUsable != "" {
		t.Errorf("%s: %s", got.NotUsable, b)
	}
	if n := strings.Count(string(b), `":`); n < reflect.TypeFor[Spec]().NumField()-10 {
		t.Errorf("only %d names are in the filled spec: %s", n, b)
	}
}

// fill sets v, and all it holds, to values that are not zero.
func fill(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(1)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem())
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		if v.Type().Elem().Kind() != reflect.Uint8 {
			fill(v.Index(0))
		}
	case reflect.Struct:
		for i := range v.NumField() {
			fill(v.Field(i))
		}
	}
}
