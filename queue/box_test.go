package queue

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/staysup/agentbus/policy"
)

// unboxed is a turn of saved agent id in the folder as it is, that asks for no
// box.
func unboxed(id, folder string) Spec {
	return Spec{Harness: "claude", AgentID: "a_1", AgentMode: ModeDirect, AgentBox: policy.BoxNone, Folder: folder, Prompt: id}
}

// takeStart takes r's next job and starts it, and answers both.
func takeStart(t *testing.T, q *Queue, r Runner) (Job, error) {
	t.Helper()
	j, a, ok, _, err := q.Take(r.ID, lease, LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("take: %v %v", ok, err)
	}
	_, _, err = q.Start(r.ID, a.ID, a.Number, lease)
	return j, err
}

// A turn that asks for no box starts while its agent's key allows it, as every
// key not narrowed does. Under a key that lost the line, itself or one above
// it, it never starts: the job ends failed with the line named, its attempt
// has no start, and the runner hears that it is no longer current.
func TestTheKeyDecidesATurnWithNoBox(t *testing.T) {
	for _, c := range []struct {
		name string
		spec policy.Spec
		line string // "" runs
	}{
		{"not narrowed", policy.Spec{}, ""},
		{"forbid delete", policy.Spec{Forbid: lines("delete")}, ""},
		{"forbid box", policy.Spec{Forbid: lines("box")}, "forbid box"},
		{"forbid box on none", policy.Spec{Forbid: []policy.Rule{{Action: "box", On: "Box::none"}}}, "forbid box on Box::none"},
		{"forbid permissions", policy.Spec{Forbid: lines("permissions")}, "forbid permissions"},
		{"forbid permissions but box", policy.Spec{Forbid: []policy.Rule{{Action: "permissions", Except: []string{"box"}}}}, ""},
		{"allow read", policy.Spec{Allow: lines("read")}, "no allow matches"},
		{"allow read and box", policy.Spec{Allow: append(lines("read"), policy.Rule{Action: "box", On: "Box::none"})}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, _ := open(t)
			r := runner(t, q, 5)
			key := agentKey(t, q, "a_1")
			// The line is read as the turn starts: narrowed after the ask holds.
			j := makeJob(t, q, unboxed("p", "/x"))
			setLines(t, q, key, 1, c.spec)
			taken, err := takeStart(t, q, r)
			if taken.ID != j.ID || taken.Spec.Wall != "" {
				t.Fatalf("took %s with wall %q, want %s with none", taken.ID, taken.Spec.Wall, j.ID)
			}
			got := get(t, q, j.ID)
			if c.line == "" {
				if err != nil || got.State != Running {
					t.Fatalf("start: %v, %s; want it running", err, got.State)
				}
				// A running turn keeps what it started with.
				setLines(t, q, key, 2, policy.Spec{Forbid: lines("box")})
				if got = get(t, q, j.ID); got.State != Running || got.CancelRequested {
					t.Errorf("narrowed while it runs: %s, cancel %v", got.State, got.CancelRequested)
				}
				return
			}
			if !errors.Is(err, ErrStale) {
				t.Errorf("start: %v, want ErrStale", err)
			}
			res, _ := ReadResult(got.Result)
			if got.State != Failed || got.Reason != ReasonNoBox || got.Ended == nil || !strings.Contains(res.Refused, key+" "+c.line) && !strings.Contains(res.Refused, key+": "+c.line) {
				t.Errorf("ended %s %q %q, want failed, naming %s %s", got.State, got.Reason, res.Refused, key, c.line)
			}
			if len(got.Attempts) != 1 || got.Attempts[0].State != Failed || got.Attempts[0].Started != nil {
				t.Errorf("attempts %+v, want one that never started", got.Attempts)
			}
			// Its lane is free: the next turn in the folder is taken.
			setLines(t, q, key, 2, policy.Spec{})
			makeJob(t, q, unboxed("next", "/x"))
			if _, err := takeStart(t, q, r); err != nil {
				t.Errorf("the next turn: %v", err)
			}
		})
	}
}

// A turn in the box needs no line: under a key with none it runs, boxed, in the
// folder and in a copy, one whose agent asks for none in a copy too.
func TestTheBoxNeedsNoLine(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 5)
	setLines(t, q, agentKey(t, q, "a_1"), 1, policy.Spec{Forbid: lines("box")})
	inFolder, inCopy := unboxed("a", "/a"), unboxed("b", "/b")
	inFolder.AgentBox, inCopy.Isolate = "", true
	for _, sp := range []Spec{inFolder, inCopy} {
		makeJob(t, q, sp)
		if j, err := takeStart(t, q, r); err != nil || j.Spec.Wall != WallCopy {
			t.Errorf("%s: wall %q, %v; want it started in the Copy wall", sp.Folder, j.Spec.Wall, err)
		}
	}
}

// A turn on no saved agent (a command line, a harness by itself) runs as its
// asker does: the person's with no box, as before; one a turn asked for, or an
// on a turn made delivers, in the box when that turn is in it.
func TestABuiltInTurnTakesItsAskersBox(t *testing.T) {
	q, _ := open(t)
	open, boxed, copied := unboxed("o", "/o"), unboxed("b", "/b"), unboxed("c", "/c")
	boxed.AgentBox, copied.Isolate = "", true
	turn := func(sp Spec) string { return makeJob(t, q, sp).Turn }
	of := func(by string) Links { return Links{Chain: &Chain{Root: "s_r", Depth: 1, By: by}} }
	asker := turn(boxed)
	for _, c := range []struct {
		name  string
		links Links
		wall  string
	}{
		{"the person's", Links{}, ""},
		{"asked by one with no box", of(turn(open)), ""},
		{"asked by one in the box", of(asker), WallCopy},
		{"asked by one in a copy", of(turn(copied)), WallCopy},
		{"asked by a turn nobody knows", of("t_gone"), WallCopy},
		{"delivered by an on of one in the box", Links{MadeBy: asker}, WallCopy},
	} {
		for _, h := range []string{"shell", "claude"} {
			// What the caller put there is not read.
			j, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: h, Folder: "/x", Prompt: "ls", AgentBox: "none"}, c.links)
			if err != nil {
				t.Fatal(err)
			}
			if j.Spec.Wall != c.wall {
				t.Errorf("%s, %s: wall %q, want %q", c.name, h, j.Spec.Wall, c.wall)
			}
			// What it asks for in turn follows the same way.
			next, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "shell", Folder: "/x", Prompt: "ls"}, of(j.Turn))
			if err != nil || next.Spec.Wall != c.wall {
				t.Errorf("%s, %s: the command it asks for has wall %q, %v; want %q", c.name, h, next.Spec.Wall, err, c.wall)
			}
		}
	}
}

// The take reads the wall in SQL, by the same rule as WallOf.
func TestWallOfInSQL(t *testing.T) {
	q, _ := open(t)
	for _, kind := range []string{KindTurn, KindPutAway} {
		for _, place := range []Spec{{Folder: "/x"}, {Folder: "/x", Isolate: true}, {RepoRef: "fld_0123456789abcdef"}} {
			for _, mode := range []string{"", ModeSandbox} {
				for _, box := range []string{"", "none", "None", "other"} {
					sp := place
					sp.Mode, sp.AgentBox = mode, box
					b, _ := json.Marshal(sp)
					var wall string
					var inPlace bool
					if err := q.db.QueryRow(`SELECT `+wallOf+`, `+boxInPlace+` FROM (SELECT ? AS kind, ? AS spec) j`, kind, string(b)).Scan(&wall, &inPlace); err != nil {
						t.Fatal(err)
					}
					want := WallOf(kind, sp)
					if wall != want || inPlace != (want != "" && TurnMode(kind, sp) == ModeDirect) {
						t.Errorf("%s %s: SQL says wall %q, in place %v; WallOf says %q", kind, b, wall, inPlace, want)
					}
				}
			}
		}
	}
}

// A runner of an older build runs every turn in the folder as it is with no
// wall, so it is never handed one that has the box, not even to refuse it. It
// takes the turns it runs rightly: one with no box, and one in a copy. A runner
// of this build that can build no wall takes the boxed one, and refuses it.
func TestAnOlderRunnerGetsNoBoxedTurnInTheFolder(t *testing.T) {
	q, _ := open(t)
	old := capsRunner(t, q, nil, &Capabilities{Machine: conA, Wall: &WallReport{Engine: "srt", Levels: []string{WallCopy, WallSandbox}}})
	boxed := unboxed("boxed", "/boxed")
	boxed.AgentBox = ""
	waits := makeJob(t, q, boxed)
	copied := unboxed("copy", "/copy")
	copied.Isolate = true
	for _, sp := range []Spec{unboxed("none", "/none"), copied} {
		want := makeJob(t, q, sp)
		if j, _, ok, _, err := q.Take(old.ID, lease, LaneInteractive); err != nil || !ok || j.ID != want.ID {
			t.Fatalf("the older runner took %q %v %v, want the %s turn", j.ID, ok, err, sp.Prompt)
		}
	}
	if j, _, ok, _, _ := q.Take(old.ID, lease, LaneInteractive); ok {
		t.Fatalf("the older runner took %s, a boxed turn in the folder", j.Spec.Prompt)
	}
	// The older one lists the level, and still does not stand in the way.
	broken := capsRunner(t, q, nil, &Capabilities{Machine: conB, Wall: &WallReport{Engine: "srt", Problem: "x", InPlace: true}})
	if j, _, ok, _, err := q.Take(broken.ID, lease, LaneInteractive); err != nil || !ok || j.ID != waits.ID || j.Spec.Wall != WallCopy {
		t.Fatalf("this build's runner with no wall took %q %v %v, want the boxed turn, to refuse it", j.ID, ok, err)
	}
}
