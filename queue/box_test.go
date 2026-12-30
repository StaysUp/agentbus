package queue

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
)

// inFolder is a turn of saved agent id in the folder as it is.
func inFolder(id, folder string) Spec {
	return Spec{Harness: "claude", AgentID: "a_1", AgentMode: policy.Direct, Folder: folder, Prompt: id}
}

// noBox says j, as a runner is handed it, runs in no box, for a runner of 0.7.8
// too: its job says none in words, names no wall, and is in no boxed scratch.
func noBox(j Job) bool {
	return j.Spec.AgentBox == policy.BoxNone && j.Spec.Wall == "" && !j.Spec.ScratchBoxed && WallOf(j.Kind, j.Spec) == ""
}

// takeStart takes r's next job and starts it, and answers both.
func takeStart(t *testing.T, q *Queue, r Runner) (Job, error) {
	t.Helper()
	j, a, ok, err := q.Take(r.ID, lease, LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("take: %v %v", ok, err)
	}
	_, _, err = q.Start(r.ID, a.ID, a.Number, lease)
	return j, err
}

// A command acts with its caller's key, whatever way it was asked for and whatever
// the caller of this package put in its spec; so does what it asks for in turn. It
// runs with no box, one asked for by an agent saved with the box or by an earlier
// release's turn in a copy too, and so does an agent of box: asker, on its own key.
func TestACommandTakesItsCallersKeyAndNoBox(t *testing.T) {
	q, _ := open(t)
	saveAgents(t, q, "a_open", "a_boxed", "a_copied")
	of := func(by string) Links { return Links{Chain: &Chain{Root: "s_r", Depth: 1, By: by}} }
	turn := func(agent string, change func(*Spec)) string {
		sp := inFolder(agent, "/"+agent)
		sp.AgentID = ids.AgentID(agent)
		change(&sp)
		return makeJob(t, q, sp).Turn
	}
	open := turn("a_open", func(*Spec) {})
	boxed := turn("a_boxed", func(sp *Spec) { sp.AgentBox = "" })
	// One an earlier release left running in a copy, whose agent asks for no box.
	copied := turn("a_copied", func(*Spec) {})
	if _, err := q.db.Exec(`UPDATE jobs SET spec = json_set(spec, '$.isolate', json('true')) WHERE turn = ?`, copied); err != nil {
		t.Fatal(err)
	}
	person, err := q.CreateKey(DefaultTeam, "mine", policy.Spec{}, nil, "h-mine", q.now())
	if err != nil {
		t.Fatal(err)
	}
	root, err := rootOf(q.db, DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		links Links
		key   string
	}{
		{"the person's, with no key", Links{}, root},
		{"the person's, with an API key", Links{KeyID: person.ID}, person.ID},
		{"asked by one with no box", of(open), agentKey(t, q, "a_open")},
		{"asked by one in the box", of(boxed), agentKey(t, q, "a_boxed")},
		{"asked by one in a copy", of(copied), agentKey(t, q, "a_copied")},
		{"asked by one in the box, whose tree a person's key began", Links{KeyID: person.ID, Chain: of(boxed).Chain}, agentKey(t, q, "a_boxed")},
		{"by an on of one in the box", Links{MadeBy: boxed}, agentKey(t, q, "a_boxed")},
		{"by an on of one with no box", Links{MadeBy: open}, agentKey(t, q, "a_open")},
		{"by an on of an API key", Links{MadeBy: person.ID}, person.ID},
	} {
		// In a new session and as a follow-up in one that has turns.
		for _, session := range []string{"", "s_follow"} {
			j, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "shell", Folder: "/x", Prompt: "ls", AgentBox: "none", AgentKey: root, Session: ids.SessionID(session)}, c.links)
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			if !noBox(j) || j.Spec.AgentKey != c.key {
				t.Errorf("%s: box %q wall %q with key %s, want none with %s", c.name, j.Spec.AgentBox, j.Spec.Wall, j.Spec.AgentKey, c.key)
			}
			next, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "shell", Folder: "/x", Prompt: "ls"}, of(j.Turn))
			if err != nil || !noBox(next) || next.Spec.AgentKey != c.key {
				t.Errorf("%s: the command it asks for has box %q and key %s, %v; want none and %s", c.name, next.Spec.AgentBox, next.Spec.AgentKey, err, c.key)
			}
			asked, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", AgentID: "claude", AgentBox: policy.BoxAsker, Folder: "/x", Prompt: "hi", Session: ids.SessionID(session)}, c.links)
			if err != nil || !noBox(asked) || asked.Spec.AgentKey != agentKey(t, q, "claude") {
				t.Errorf("%s: an agent of box asker has box %q, %v; want none, on its own key", c.name, asked.Spec.AgentBox, err)
			}
		}
	}
	// A caller nobody knows has no key to lend, so there is no command.
	if _, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "shell", Folder: "/x", Prompt: "ls"}, of("t_gone")); !errors.Is(err, ErrNoAgentKey) {
		t.Errorf("a command of a turn nobody knows: %v, want ErrNoAgentKey", err)
	}
}

// A command acts with its caller's key, a person's too: the lines it runs with are
// that key's, and once that key ends, one that waits never starts.
func TestACommandDoesNoMoreThanItsCallersKey(t *testing.T) {
	for _, asks := range []string{"a turn", "an API key"} {
		t.Run(asks, func(t *testing.T) {
			q, _ := open(t)
			r := runner(t, q, 5)
			key := agentKey(t, q, "a_1")
			links, lane := Links{Chain: &Chain{Root: "s_r", Depth: 1}}, LaneDelegated
			if asks == "a turn" {
				asker := makeJob(t, q, inFolder("asker", "/a"))
				if _, err := takeStart(t, q, r); err != nil {
					t.Fatal(err)
				}
				links.Chain.By = asker.Turn
			} else {
				k, err := q.CreateKey(DefaultTeam, "mine", policy.Spec{}, nil, "h-mine", q.now())
				if err != nil {
					t.Fatal(err)
				}
				key, links, lane = k.ID, Links{KeyID: k.ID}, LaneInteractive
			}
			start := func() (Job, error) {
				j, a, ok, err := q.Take(r.ID, lease, lane)
				if err != nil || !ok {
					t.Fatalf("take: %v %v", ok, err)
				}
				_, _, err = q.Start(r.ID, a.ID, a.Number, lease)
				return j, err
			}
			command := func(folder string) Job {
				j, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "shell", Folder: folder, Prompt: "ls"}, links)
				if err != nil {
					t.Fatal(err)
				}
				return j
			}
			setLines(t, q, key, 1, policy.Spec{Forbid: lines("delete")})
			command("/b")
			j, err := start()
			if err != nil {
				t.Fatal(err)
			}
			var pinned string
			if err := q.db.QueryRow(`SELECT lines FROM attempts WHERE job = ?`, j.ID).Scan(&pinned); err != nil || !strings.Contains(pinned, key) || !strings.Contains(pinned, `"delete"`) {
				t.Errorf("the command runs with the lines %s (%v), want those of %s", pinned, err, key)
			}
			last := command("/l")
			if _, err := q.RevokeKey(DefaultTeam, key); err != nil {
				t.Fatal(err)
			}
			if j, _, ok, err := q.Take(r.ID, lease, lane); err != nil || ok {
				t.Errorf("took %s %v after its caller's key ended", j.ID, err)
			}
			if got := get(t, q, last.ID); got.State != Cancelled {
				t.Errorf("the command that waited is %s, want canceled", got.State)
			}
		})
	}
}

// The take reads the wall in SQL, by the same rule as WallOf. A scratch's
// mark is the job's own until its row is made (scratchBoxed): a turn in a
// scratch asked for with scratch own, whose agent does not ask for no box.
func TestWallOfInSQL(t *testing.T) {
	q, _ := open(t)
	for _, kind := range []string{KindTurn, KindRemove} {
		for _, place := range []Spec{{Folder: "/x"},
			{Scratch: "s_1", Workspace: "s_1"}, {Scratch: "s_1", Workspace: "s_1", ScratchOwn: true}} {
			for _, box := range []string{"", "none", "None", "other"} {
				sp := place
				sp.AgentBox = box
				b, _ := json.Marshal(sp)
				var wall string
				var inPlace, boxed bool
				if err := q.db.QueryRow(`SELECT `+wallOf+`, `+boxInPlace+`, `+scratchBoxed("j")+` FROM (SELECT ? AS kind, ? AS spec, '' AS session, ? AS team) j`,
					kind, string(b), DefaultTeam).Scan(&wall, &inPlace, &boxed); err != nil {
					t.Fatal(err)
				}
				if want := kind == KindTurn && sp.ScratchOwn && box != "none"; boxed != want {
					t.Errorf("%s %s: SQL says boxed %v, want %v", kind, b, boxed, want)
				}
				sp.ScratchBoxed = boxed
				want := WallOf(kind, sp)
				if wall != want || inPlace != (want != "") {
					t.Errorf("%s %s: SQL says wall %q, in place %v; WallOf says %q", kind, b, wall, inPlace, want)
				}
			}
		}
	}
}
