package queue

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
)

// asSent is job j as its runner reads it off the wire.
func asSent(t *testing.T, j Job) Job {
	t.Helper()
	b, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"agent_box":"none"`) {
		t.Errorf("the job says no agent_box none, and a runner of 0.7.8 then builds the box: %s", b)
	}
	var got Job
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// A new turn runs with no box, and a caller's own word of one is not kept. A runner that can build no wall takes it, one
// of a build before the wall and one whose probe failed too.
func TestANewTurnHasNoBox(t *testing.T) {
	for _, caps := range []*Capabilities{nil, {OS: "darwin"},
		{Wall: &WallReport{Engine: "srt", Problem: "srt is not installed", InPlace: true}},
		{Wall: &WallReport{Engine: "srt", Levels: []string{WallCopy, "sandbox"}}}} {
		q, _ := open(t)
		r := capsRunner(t, q, nil, caps)
		for _, box := range []string{"", "none", "asker", "other"} {
			sp := inFolder("p "+box, "/x"+box)
			sp.AgentBox = box
			made := makeJob(t, q, sp)
			j, err := takeStart(t, q, r)
			if err != nil || j.ID != made.ID || !noBox(asSent(t, j)) || !noBox(made) {
				t.Errorf("saved with box %q: %+v, %v; want it started with none", box, j.Spec, err)
			}
			if stored := storedSpec(t, q, j.ID); stored.AgentBox != "none" || namesTheBox(rawSpec(t, q, j.ID)) {
				t.Errorf("saved with box %q: stored as %s, want none", box, rawSpec(t, q, j.ID))
			}
		}
	}
}

// storedSpec is job id's spec as its row holds it.
func storedSpec(t *testing.T, q *Queue, id string) (sp Spec) {
	t.Helper()
	if err := json.Unmarshal([]byte(rawSpec(t, q, id)), &sp); err != nil {
		t.Fatal(err)
	}
	return sp
}

func rawSpec(t *testing.T, q *Queue, id string) (raw string) {
	t.Helper()
	if err := q.db.QueryRow(`SELECT spec FROM jobs WHERE id = ?`, id).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

// boxedRow makes job id's row what 0.7.8 stored for a turn in the box: no word of
// agent_box, its wall, and the words of a boxed scratch.
func boxedRow(t *testing.T, q *Queue, id string) string {
	t.Helper()
	if _, err := q.db.Exec(`UPDATE jobs SET spec = json_set(json_remove(spec, '$.agent_box'), '$.wall', 'copy', '$.scratch_own', json('true'), '$.scratch_boxed', json('true')) WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	return rawSpec(t, q, id)
}

// A boxed turn 0.7.8 queued in a boxed scratch, and one in a folder, run with no box
// under this version, on a runner with no wall, and their rows are not rewritten. The
// scratch keeps its row, so its next turns, a command's too, go to the same machine
// and start there as in any scratch.
func TestABoxedTurnQueuedBeforeRunsWithNoBox(t *testing.T) {
	q, _ := open(t)
	r := capsRunner(t, q, nil, &Capabilities{Machine: conA, Scratch: true})
	first := scratchTurn("s1", "s1")
	inScratch := makeJob(t, q, first)
	raw := map[string]string{inScratch.ID: boxedRow(t, q, inScratch.ID)}
	if _, err := q.db.Exec(`INSERT INTO copies(id, team, runner, kind, folder, created, boxed) VALUES('s1', ?, ?, ?, '', 1, 1)`, DefaultTeam, r.ID, WorkspaceScratch); err != nil {
		t.Fatal(err)
	}
	start := func(want string) Attempt {
		t.Helper()
		j, a := take(t, q, r)
		if j.ID != want || !noBox(asSent(t, j)) {
			t.Fatalf("took %s %+v, want %s with no box", j.ID, j.Spec, want)
		}
		if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
			t.Fatalf("start %s: %v", want, err)
		}
		return a
	}
	a := start(inScratch.ID)
	inPlace := makeJob(t, q, inFolder("in place", "/x"))
	raw[inPlace.ID] = boxedRow(t, q, inPlace.ID)
	start(inPlace.ID)
	for id, was := range raw {
		if now := rawSpec(t, q, id); now != was {
			t.Errorf("the row was rewritten:\n%s\n%s", was, now)
		}
	}
	endTurn(t, q, r, a, Finish{Status: Finished, Session: "s1"})

	// The next turn, and a command, which such a scratch once put in the box.
	next := scratchTurn("s1", "s1")
	next.Prompt = "next"
	for _, sp := range []Spec{next, {Harness: "shell", Prompt: "git status", Session: ids.SessionID("s1"), Workspace: "s1", Scratch: "s1"}} {
		made, _, err := q.Create(DefaultTeam, KindTurn, "", sp, Links{})
		if err != nil {
			t.Fatal(err)
		}
		endTurn(t, q, r, start(made.ID), Finish{Status: Finished, Session: "s1"})
	}
	// An exec job of a build before 0.7 is refused there no more.
	ex := commandIn(t, q, "s1", "s1", inScratch.Turn, "make")
	if j, a := take(t, q, r); j.ID != ex.ID {
		t.Errorf("took %s, want the command", j.ID)
	} else if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
		t.Errorf("a command job in the scratch: %v", err)
	}
	m, err := q.ScratchMachines(DefaultTeam)
	if err != nil || m["s1"] != conA {
		t.Errorf("the scratch is on %q, %v; want its machine", m["s1"], err)
	}
}

// A scratch made now is marked boxed by nothing, whatever a row waiting since 0.7.8
// says, so that release going back in finds no boxed scratch whose turn ran in none.
func TestANewScratchIsNotMarkedBoxed(t *testing.T) {
	q, _ := open(t)
	r := capsRunner(t, q, nil, &Capabilities{Machine: conA, Scratch: true})
	first := scratchTurn("s1", "s1")
	boxedRow(t, q, makeJob(t, q, first).ID)
	_, a := take(t, q, r)
	if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
		t.Fatal(err)
	}
	var boxed bool
	if err := q.db.QueryRow(`SELECT boxed FROM copies WHERE id = 's1' AND kind = ?`, WorkspaceScratch).Scan(&boxed); err != nil || boxed {
		t.Errorf("the scratch's row: boxed %v, %v; want unmarked", boxed, err)
	}
}

// The box's words left the vocabulary. A key that holds one is made and is warned of
// it, and one below it fits whatever either says of the box: such a line gives nothing.
func TestABoxLineIsMadeAndFitsAnywhere(t *testing.T) {
	box := policy.Rule{Action: "box", On: "Box::none"}
	but := policy.Rule{Action: "permissions", Except: []string{"box"}}
	for _, c := range []struct {
		name         string
		above, below policy.Spec
	}{
		{"but box, below it but box", policy.Spec{Forbid: []policy.Rule{but}}, policy.Spec{Forbid: []policy.Rule{but}}},
		{"but box, below it an allow of the box", policy.Spec{Forbid: []policy.Rule{but}}, policy.Spec{Allow: []policy.Rule{box}}},
		{"an allow of the box, below it the same", policy.Spec{Allow: []policy.Rule{box}}, policy.Spec{Allow: []policy.Rule{box}}},
		{"an allow but of the box, below it one with it", policy.Spec{Allow: []policy.Rule{but}}, policy.Spec{Allow: []policy.Rule{box}}},
		{"an allow but of the box, below it the rest", policy.Spec{Allow: []policy.Rule{but}}, policy.Spec{Allow: lines("permissions")}},
		{"an allow of some levels, below it one with the box", policy.Spec{Allow: lines("read", "permissions")}, policy.Spec{Allow: append(lines("read"), box)}},
	} {
		q, _ := open(t)
		if w := strings.Join(append(c.above.Warnings(nil), c.below.Warnings(nil)...), "; "); !strings.Contains(w, `"box" is no action AgentBus knows`) {
			t.Errorf("%s: warned %q, want the box named as unknown", c.name, w)
		}
		above, err := q.CreateKey(DefaultTeam, "above", c.above, nil, "h-above", q.now())
		if err != nil {
			t.Fatal(err)
		}
		if _, err = q.CreateKey(DefaultTeam, "below", c.below, &By{KeyID: above.ID}, "h-below", q.now()); err != nil {
			t.Errorf("%s: %v, want it to fit", c.name, err)
		}
	}
}

// A key's lines decide nothing of the box: each form an earlier release took is
// kept, a turn of its agent starts, and a narrower key below it still fits.
func TestAKeysBoxLinesStopNoTurn(t *testing.T) {
	for _, c := range []struct {
		name string
		spec policy.Spec
	}{
		{"not narrowed", policy.Spec{}},
		{"forbid box", policy.Spec{Forbid: lines("box")}},
		{"forbid box on none", policy.Spec{Forbid: []policy.Rule{{Action: "box", On: "Box::none"}}}},
		{"forbid permissions", policy.Spec{Forbid: lines("permissions")}},
		{"forbid permissions but box", policy.Spec{Forbid: []policy.Rule{{Action: "permissions", Except: []string{"box"}}}}},
		{"forbid permissions but another", policy.Spec{Forbid: []policy.Rule{{Action: "permissions", Except: []string{"createKey"}}}}},
		{"allow read", policy.Spec{Allow: lines("read")}},
		{"allow read and box", policy.Spec{Allow: append(lines("read"), policy.Rule{Action: "box", On: "Box::none"})}},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, _ := open(t)
			r := runner(t, q, 5)
			key := agentKey(t, q, "a_1")
			j := makeJob(t, q, inFolder("p", "/x"))
			setLines(t, q, key, 1, c.spec)
			taken, err := takeStart(t, q, r)
			if got := get(t, q, j.ID); err != nil || taken.ID != j.ID || got.State != Running || !noBox(taken) {
				t.Fatalf("its turn: %v, %s; want it running with no box", err, got.State)
			}
			below := c.spec
			below.Forbid = append(lines("delete"), c.spec.Forbid...)
			if _, err := q.CreateKey(DefaultTeam, "narrower", below, byRef(key), "hash", time.Unix(1_800_000_200, 0)); err != nil {
				t.Errorf("a narrower key below it: %v", err)
			}
		})
	}
}
