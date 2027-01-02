package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// Alice's work ran and waits on Bob's machine. Who reads all of Alice's work and may not
// list that machine is told all of it, and not where: each read of the table, with no turn
// that waits and with one, and the stream are walked for the machine's id and its name.
// The root, and Alice, whose lines name no tree, are told as they were.
func TestNoRowNamesAMachineThatIsNotListed(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	const ref, name = "fld_00000000000000a1", "walrus-box"
	boxOf(t, x.env, name, x.bob.key.ID, queue.Capabilities{Machine: box1, OS: "linux", Scratch: true, Folders: []queue.FolderInfo{{Ref: ref, Name: "site"}}})
	alice := x.alice.key.Key
	ran := x.turnBy(t, alice, `{"agent":"`+x.alice.agentName+`","prompt":"hi","scratch":"own","on":"`+box1+`"}`)
	// Its runner ran a turn, so the session is that machine's.
	rn, err := x.q.Machine(queue.DefaultTeam, box1)
	if err != nil {
		t.Fatal(err)
	}
	for done := false; !done; { // and the turns that waited before it
		j, a, ok, err := x.q.Take(rn.ID, time.Minute, queue.LaneInteractive)
		if err != nil || !ok {
			t.Fatalf("take: %v %v", ok, err)
		}
		if _, _, err := x.q.Start(rn.ID, a.ID, a.Number, time.Minute); err != nil {
			t.Fatal(err)
		}
		if _, err := x.q.End(rn.ID, a.ID, a.Number, queue.Finish{Status: queue.Finished, Session: j.Session, Result: []byte(`{}`)}); err != nil {
			t.Fatal(err)
		}
		done = j.Turn == ran.Turn
	}
	folder := x.turnBy(t, alice, `{"agent":"`+x.alice.agentName+`","prompt":"hi","folder_ref":"`+ref+`","on":"`+box1+`"}`)
	tellDue(t, x.env)
	for _, e := range []event.Event{
		{ID: "ts_ran", Kind: event.TurnStarted, Session: ran.Session, Turn: ran.Turn, Time: x.at, AgentID: x.alice.agent},
		{ID: "tt_ran", Kind: event.TurnTaken, JobSession: ran.Session, Turn: ran.Turn, Time: x.at, Runner: box1},
		{ID: "fr_ran", Kind: event.FilesRemoved, Session: ran.Session, Time: x.at, Machine: box1, Removed: &event.Removed{}},
		{ID: "ts_old", Kind: event.TurnStarted, Session: x.alice.session, Turn: "t_old", Time: x.at, AgentID: x.alice.agent},
		{ID: "tt_old", Kind: event.TurnTaken, JobSession: x.alice.session, Turn: "t_old", Time: x.at, Runner: box1},
	} {
		if _, _, err := x.store.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	ws := x.workspaceOf(t, folder.Session)
	people := []person{{session: ran.Session, turn: ran.Turn, workspace: ws}, {session: folder.Session, turn: folder.Turn, workspace: ws}, {session: x.alice.session, turn: "t_old", workspace: ws}}
	// at is where bearer is told of the machine, by each read and by the stream.
	at := func(bearer, end string) (out []string) {
		t.Helper()
		note := func(what, raw string) {
			var v any
			if json.Unmarshal([]byte(raw), &v) != nil {
				return
			}
			for _, w := range []string{box1, name} {
				for _, f := range fieldsWith(v, w, what+": ") {
					if !slices.Contains(out, f) {
						out = append(out, f)
					}
				}
			}
		}
		for _, rt := range routes {
			if rt.method != http.MethodGet || rt.public || rt.self || rt.op == "streamEvents" || rt.op == "turnProcesses" {
				continue // the processes of a turn wait for its runner
			}
			for _, p := range people {
				p.agent, p.autoName, p.run, p.key = x.alice.agent, x.alice.autoName, x.alice.run, x.alice.key
				id, _ := thingOf(rt, p)
				_, raw := with(t, x.env, bearer, "GET", pathOf(rt, firstNonEmpty(id, "x")), "")
				note(rt.op, raw)
			}
		}
		// One session's turns, none of which waits.
		_, raw := with(t, x.env, bearer, "GET", "/api/v0/turns?session="+x.alice.session, "")
		if !tellsAt(raw, "turns.id", "t_old") {
			t.Errorf("the turn itself is not told: %s", raw)
		}
		note("listTurns of one", raw)
		if _, _, err := x.store.Append(event.Event{ID: end, Kind: event.Kind(end), Session: x.alice.session, Time: x.at}); err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(streamUntil(t, x.env, bearer, end), "\n") {
			if d, ok := strings.CutPrefix(line, "data: "); ok {
				var k struct{ Kind string }
				if err := json.Unmarshal([]byte(d), &k); err != nil {
					t.Fatal(err)
				}
				note(k.Kind, d)
			}
		}
		slices.Sort(out)
		return out
	}
	wide := append(onTree(x.alice.key.ID, "read"), policy.Rule{Action: "listRunners", On: "Tree::" + x.alice.key.ID})
	readers := map[string]string{
		"alice's tree alone": x.keyOf(t, token, "reader", wide...).Key,
		"all but bob's tree": keyWith(t, x.env, token, "not his", `"policy":{"allow":[{"action":"read","on":"Tree::`+x.keyID(t)+`"}],"forbid":[{"action":"read","on":"Tree::`+x.bob.key.ID+`"}]}`).Key,
	}
	// Two that may list no machine at all: Codex's case, and one of the whole tree, which lists
	// the folders and the tools of each machine too.
	none := policy.Rule{Action: "listRunners"}
	for who, allow := range map[string][]policy.Rule{"none of alices": onTree(x.alice.key.ID, "read"), "none of all": append(onTree(x.keyID(t), "read"), policy.Rule{Action: "listFolders"}, policy.Rule{Action: "listHarnesses"})} {
		readers[who] = keyWith(t, x.env, token, who, `"policy":`+string(mustJSON(t, policy.Spec{Allow: allow, Forbid: []policy.Rule{none}}))).Key
	}
	if _, raw := with(t, x.env, readers["none of all"], "GET", "/api/v0/folders", ""); !tellsAt(raw, "folders.ref", ref) {
		t.Errorf("the folder itself is not listed: %s", raw)
	}
	rows := []string{"getSession: .session.runner", "getTurn: .turn.machine", "getWorkspace: .machine", "listSessions: .sessions.runner", "listTurns of one: .turns.machine",
		"listTurns: .turns.machine", "listWorkspaces: .workspaces.machine", "sessionEvents: .events.machine", "session.created: .machine", "turn.taken: .runner", "workspace.created: .machine", "files.removed: .machine"}
	for who, bearer := range map[string]string{"the root": token, "alice": alice} {
		got := at(bearer, "x.end."+strings.Fields(who)[0])
		for _, row := range rows {
			if !slices.Contains(got, row) {
				t.Errorf("%s is not told %s: %v", who, row, got)
			}
		}
	}
	for who, bearer := range readers {
		if got := at(bearer, "x.end."+strings.NewReplacer(" ", "_", "'", "").Replace(who)); len(got) != 0 {
			t.Errorf("%s: the machine is named by %v", who, got)
		}
	}

	// Once it is removed, what its sessions are refused with names it to the same.
	execDB(t, x.jobsDB, `UPDATE runners SET seen = 0 WHERE json_extract(caps, '$.machine') = '`+box1+`'`)
	if err := x.q.RemoveRunner(queue.DefaultTeam, box1); err != nil {
		t.Fatal(err)
	}
	tellDue(t, x.env)
	no := event.Event{ID: "dr_1", Kind: event.DeliveryRefused, Session: ran.Session, Time: x.at, Error: `the asking session's machine "` + name + `" was removed`}
	ended := event.Event{ID: "te_1", Kind: event.TurnEnded, JobSession: folder.Session, Turn: folder.Turn, Time: x.at, Error: queue.RunnerRemovedWhy(name)}
	for _, e := range []event.Event{no, ended} {
		if _, _, err := x.store.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	told := []string{"getSession: .session.why", "getTurn: .turn.error", "listSessions: .sessions.why", "listTurns: .turns.error", "delivery.refused: .error", "turn.ended: .error"}
	for who, bearer := range map[string]string{"the root": token, "alice": alice} {
		got := at(bearer, "x.gone."+strings.Fields(who)[0])
		for _, row := range append(told, rows...) {
			if !slices.Contains(got, row) {
				t.Errorf("removed: %s is not told %s: %v", who, row, got)
			}
		}
	}
	for who, bearer := range readers {
		if got := at(bearer, "x.gone."+strings.NewReplacer(" ", "_", "'", "").Replace(who)); len(got) != 0 {
			t.Errorf("removed: %s: the machine is named by %v", who, got)
		}
		var s OneSession
		if _, raw := with(t, x.env, bearer, "GET", "/api/v0/sessions/"+ran.Session, ""); json.Unmarshal([]byte(raw), &s) != nil || !strings.HasPrefix(s.Session.Why, "this session belongs to a machine, which was removed, so") {
			t.Errorf("removed: %s is told why: %q", who, s.Session.Why)
		}
	}
	send := `{"session":"` + ran.Session + `","prompt":"again"}`
	if code, raw := with(t, x.env, alice, "POST", "/api/v0/turns", send); code != http.StatusConflict || !strings.Contains(raw, name) {
		t.Errorf("alice sends again: %d %s", code, raw)
	}
	// With no line on a tree, one that may list no machine is told each id, as ever.
	x.lines(t, x.alice.key.ID, policy.Spec{Forbid: []policy.Rule{none}})
	got := at(alice, "x.plain")
	for _, row := range rows {
		if !slices.Contains(got, row) {
			t.Errorf("alice, who may list none, is not told %s: %v", row, got)
		}
	}
	// Alice's own key, once a line of it names a tree that leaves the machine out.
	x.lines(t, x.alice.key.ID, policy.Spec{Forbid: []policy.Rule{{Action: "read", On: "Tree::" + x.bob.key.ID}}})
	if code, raw := with(t, x.env, alice, "POST", "/api/v0/turns", send); code != http.StatusConflict || strings.Contains(raw, name) || !strings.Contains(raw, "a machine, which was removed") {
		t.Errorf("alice sends again, and may not list it: %d %s", code, raw)
	}
}

// A turn is told the machine it runs on itself, though its key may list none, and no other.
func TestATurnIsToldItsOwnMachineAlone(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	boxOf(t, x.env, "own-box", x.bob.key.ID, queue.Capabilities{Machine: box1, OS: "linux", Scratch: true})
	boxOf(t, x.env, "other-box", x.bob.key.ID, queue.Capabilities{Machine: box2, OS: "linux", Scratch: true})
	x.lines(t, agentKeyID(t, x.env, x.alice.agent), policy.Spec{Allow: onTree(x.alice.key.ID, "read"), Forbid: []policy.Rule{{Action: "listRunners"}}})
	asked := func(machine string) Started {
		return x.turnBy(t, x.alice.key.Key, `{"agent":"`+x.alice.agentName+`","prompt":"hi","scratch":"own","on":"`+machine+`"}`)
	}
	own, other := asked(box1), asked(box2)
	rn, err := x.q.Machine(queue.DefaultTeam, box1)
	if err != nil {
		t.Fatal(err)
	}
	startedOn(t, x.env, rn.ID, own.Turn)
	tellDue(t, x.env)
	for i, c := range []struct{ turn, machine string }{{own.Turn, box1}, {other.Turn, box2}} {
		for who, bearer := range map[string]string{"the turn": "tok_" + own.Turn, "alice": x.alice.key.Key} {
			code, raw := with(t, x.env, bearer, "GET", "/api/v0/turns/"+c.turn, "")
			want := ""
			if who == "alice" || i == 0 {
				want = c.machine
			}
			var one OneTurn
			if code != http.StatusOK || json.Unmarshal([]byte(raw), &one) != nil || one.Turn.Machine != want {
				t.Errorf("%s, of the turn on %s: %d %q, want %q", who, c.machine, code, one.Turn.Machine, want)
			}
		}
	}
}

// What an agent or a vendor said is told as it was said, though it reads like AgentBus's own
// reason for a removed machine. AgentBus's own is told without the machine's name.
func TestOnlyAgentBusOwnReasonLosesTheMachine(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	reader := x.keyOf(t, token, "reader", onTree(x.alice.key.ID, "read")...).Key
	text := queue.RunnerRemovedWhy("sample")
	for turn, c := range map[string]struct {
		of   *event.ErrorOf
		want string
	}{
		"t_agent":   {&event.ErrorOf{Author: event.ErrorTurn}, text},
		"t_vendor":  {&event.ErrorOf{Author: event.ErrorService}, text},
		"t_own":     {&event.ErrorOf{Author: event.ErrorAgentBus, Kind: event.WhyRefused}, queue.UnnamedRemoved(text)},
		"t_unknown": {nil, queue.UnnamedRemoved(text)},
	} {
		for _, e := range []event.Event{
			{ID: turn + "t", Kind: event.TurnStarted, Session: x.alice.session, Turn: turn, Time: x.at, AgentID: x.alice.agent},
			{ID: turn + "s", Kind: event.RunStarted, Session: x.alice.session, Turn: turn, Time: x.at},
			{ID: turn + "e", Kind: event.RunEnded, Session: x.alice.session, Turn: turn, Time: x.at, State: "failed", Error: text, ErrorOf: c.of},
		} {
			if _, _, err := x.store.Append(e); err != nil {
				t.Fatal(err)
			}
		}
		var one struct{ Turn struct{ Error string } }
		code, raw := with(t, x.env, reader, "GET", "/api/v0/turns/"+turn, "")
		if _ = json.Unmarshal([]byte(raw), &one); one.Turn.Error != c.want {
			t.Errorf("%s: the turn says %d %q, want %q", turn, code, one.Turn.Error, c.want)
		}
		var list struct{ Events []event.Event }
		_, raw = with(t, x.env, reader, "GET", "/api/v0/sessions/"+x.alice.session+"/events?limit=500", "")
		_ = json.Unmarshal([]byte(raw), &list)
		i := slices.IndexFunc(list.Events, func(e event.Event) bool { return e.ID == toldID(turn+"e") })
		if i < 0 || list.Events[i].Error != c.want {
			t.Errorf("%s: its event is at %d, want the error %q: %s", turn, i, c.want, raw)
		}
	}
}
