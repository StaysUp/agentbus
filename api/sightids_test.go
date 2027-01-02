package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/packages/packagestest"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// The findings of the second review of sight at 729311c7, each as it was found.

// agentFrom078 is agentBy of a name that 0.7.8 took and no agent is given now: it is
// stored so, and the agents are read again, as by a control that starts.
func (x *sightEnv) agentFrom078(t *testing.T, bearer, name string) ids.AgentID {
	t.Helper()
	id := x.agentBy(t, bearer, "Before "+name)
	x.nameAs078(t, id, name)
	return id
}

// nameAs078 gives agent id a name as 0.7.8 stored it.
func (x *env) nameAs078(t *testing.T, id ids.AgentID, name string) {
	t.Helper()
	ag, err := x.api.cfg.Agents.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	ag.Name = name
	data, err := json.Marshal(ag)
	if err != nil {
		t.Fatal(err)
	}
	if err := x.q.SetAgent(string(id), data, agentrow.Change{Keys: []string{string(id) + ".name"}}); err != nil {
		t.Fatal(err)
	}
	if x.api.cfg.Agents, err = agents.Open(x.q, event.Owner{Kind: event.OwnerPerson, ID: ids.OwnerID(x.store.Owner())}, nil); err != nil {
		t.Fatal(err)
	}
}

// An agent of 0.7.8 may be named as another's id reads. Whose it is, is asked by its own id.
func TestAnAgentNamedAsAnothersIDIsItsMakers(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	a, b := x.alice, x.bob
	hers := string(x.agentFrom078(t, a.key.Key, string(b.agent)))
	his := string(x.agentFrom078(t, b.key.Key, string(a.agent)))
	if _, list := with(t, x.env, b.key.Key, "GET", "/api/v0/agents", ""); strings.Contains(list, hers) || !strings.Contains(list, his) {
		t.Errorf("Bob lists: %s", list)
	}
	if _, made := with(t, x.env, b.key.Key, "GET", "/api/v0/keys/"+a.key.ID+"/made", ""); strings.Contains(made, hers) {
		t.Errorf("what Alice's key made, to Bob: %s", made)
	}
	for _, c := range []struct {
		method, path, body string
		hers, his          int
	}{
		{"GET", "/api/v0/agents/ID", "", http.StatusNotFound, http.StatusOK},
		{"POST", "/api/v0/turns", `{"agent":"ID","prompt":"hi"}`, http.StatusBadRequest, http.StatusAccepted},
		{"POST", "/api/v0/sessions", `{"agent":"ID"}`, http.StatusBadRequest, http.StatusCreated},
		{"DELETE", "/api/v0/agents/ID", "", http.StatusNotFound, http.StatusNoContent},
	} {
		for id, want := range map[string]int{hers: c.hers, his: c.his} {
			if code, raw := with(t, x.env, b.key.Key, c.method, strings.Replace(c.path, "ID", id, 1), strings.Replace(c.body, "ID", id, 1)); code != want {
				t.Errorf("%s %s of %s: %d %s, want %d", c.method, c.path, id, code, raw, want)
			}
		}
	}
	// A name in other letters is the agent that has it now, not one removed.
	gone := x.agentBy(t, a.key.Key, "Dup")
	if code, raw := with(t, x.env, a.key.Key, "DELETE", "/api/v0/agents/"+string(gone), ""); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, raw)
	}
	x.agentBy(t, b.key.Key, "dup")
	x.turnBy(t, b.key.Key, `{"agent":"Dup","prompt":"hi"}`)
}

// A command in a shared session needs the session shared for runShell, as it is asked for
// nothing else, and a line that forbids it there holds.
func TestACommandInASharedSessionIsAskedAsOne(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	s := x.turnBy(t, token, `{"agent":"Writer","prompt":"hi"}`).Session
	on := func(action string) policy.Rule { return policy.Rule{Action: action, On: "Session::" + s} }
	agent := policy.Rule{Action: "startTurn", On: "Agent::Writer"}
	forbidden := allowing(on("runShell"))
	forbidden.Forbid = []policy.Rule{on("runShell")}
	for name, c := range map[string]struct {
		lines         policy.Spec
		command, turn int
	}{
		"for turns":               {allowing(on("startTurn"), agent), http.StatusForbidden, http.StatusAccepted},
		"for commands":            {allowing(on("runShell"), agent), http.StatusAccepted, http.StatusForbidden},
		"for commands, forbidden": {forbidden, http.StatusForbidden, http.StatusForbidden},
		"to read":                 {allowing(on("read"), agent), http.StatusForbidden, http.StatusForbidden},
	} {
		x.lines(t, x.keyID(t), c.lines)
		if code, raw := with(t, x.env, x.bob.key.Key, "POST", "/api/v0/turns", `{"session":"`+s+`","command":"ls"}`); code != c.command || code == http.StatusForbidden && !strings.Contains(raw, `"action":"runShell"`) {
			t.Errorf("shared %s, a command: %d %s, want %d", name, code, raw, c.command)
		}
		if code, raw := with(t, x.env, x.bob.key.Key, "POST", "/api/v0/turns", `{"session":"`+s+`","prompt":"more"}`); code != c.turn {
			t.Errorf("shared %s, a turn: %d %s, want %d", name, code, raw, c.turn)
		}
	}
	// In its own a key runs one with no line on it.
	if code, raw := with(t, x.env, x.bob.key.Key, "POST", "/api/v0/turns", `{"session":"`+x.bob.session+`","command":"ls"}`); code != http.StatusAccepted {
		t.Errorf("in its own: %d %s", code, raw)
	}
}

// A change of a machine is answered with its row as a read of it is: no login of an agent
// the caller does not see, and its key to who may read that.
func TestAMachinesRowIsTheSameFromEachRoute(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	code, raw := with(t, x.env, x.alice.key.Key, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"AtHome","harness":"codex","access":"subscription","mode":"direct","home":"agent"}`))
	var ag SavedAgent
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &ag) != nil {
		t.Fatalf("%d %s", code, raw)
	}
	const m = "con_00000000000000aa"
	if _, err := x.q.RegisterRunner(queue.DefaultTeam, "box", nil, queue.HashToken("tok-box"), &queue.Capabilities{Machine: m,
		Logins: []queue.HomeLogin{{Agent: ag.ID, Harness: "codex", Home: "/homes/quokka", Login: "no", Line: "CODEX_HOME=/homes/quokka codex login"}}}); err != nil {
		t.Fatal(err)
	}
	own := map[string]string{x.bob.key.Key: x.bob.key.ID, x.alice.key.Key: x.alice.key.ID, token: x.keyID(t)}
	for who, sees := range map[string]bool{x.bob.key.Key: false, x.alice.key.Key: true, token: true} {
		giveMachine(t, x.env, m, own[who])
		for _, c := range [][3]string{{"PUT", "/turns-at-once", `{"turns_at_once":4}`}, {"PUT", "/labels/gpu", ""}, {"DELETE", "/labels/gpu", ""}, {"GET", "", ""}} {
			code, raw := with(t, x.env, who, c[0], "/api/v0/runners/"+m+c[1], c[2])
			if code != http.StatusOK || strings.Contains(raw, "quokka") != sees || strings.Contains(raw, string(ag.ID)) != sees {
				t.Errorf("%s %s: %d, sees it %v: %s", c[0], c[1], code, sees, raw)
			}
			var row RunnerInfo
			if json.Unmarshal([]byte(raw), &row) != nil || row.Capacity != row.Delegated.AtOnce {
				t.Errorf("%s %s: at once %d of %d", c[0], c[1], row.Delegated.AtOnce, row.Capacity)
			}
		}
	}
}

// A timer in a shared session does not name an agent that is not shared.
func TestATimerNamesNoAgentItsReaderMayNotRead(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	root := x.keyID(t)
	secret := x.agentBy(t, token, "SecretAgent")
	s := x.turnBy(t, token, `{"agent":"SecretAgent","prompt":"hi"}`).Session
	for _, agent := range []string{"SecretAgent", string(secret)} { // as it was sent
		x.made(t, token, `{"every":"1h","key":"`+root+`","turn":{"session":"`+s+`","agent":"`+agent+`","prompt":"ping"}}`)
	}
	session := policy.Rule{Action: "read", On: "Session::" + s}
	for _, shared := range []bool{false, true} {
		lines := allowing(session)
		if shared {
			lines = allowing(session, policy.Rule{Action: "read", On: "Agent::SecretAgent"})
		}
		x.lines(t, root, lines)
		_, raw := with(t, x.env, x.bob.key.Key, "GET", "/api/v0/ons", "")
		if !strings.Contains(raw, `"ping"`) || strings.Contains(raw, "SecretAgent") != shared || strings.Contains(raw, string(secret)) != shared {
			t.Errorf("shared %v: %s", shared, raw)
		}
	}
}

// 0.7.8 wrote the session of a timer that a key registered for one below it with both
// keys, and no origin. The timer asked with the lower one, whose lines share it.
func TestASessionOfAKeysTimerFromBefore080(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	sub := keyWith(t, x.env, x.alice.key.Key, "sub", "")
	reader := keyWith(t, x.env, sub.Key, "reader", "")
	x.agentBy(t, sub.Key, "SubWorker")
	x.made(t, x.alice.key.Key, `{"every":"1h","key":"`+sub.ID+`","turn":{"agent":"SubWorker","prompt":"tick"}}`)
	x.goes(t, time.Hour)
	events, err := x.store.WholeEvents(event.SessionCreated, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	const old = "aaaaaaaaaaaaaaaa"
	e := events[len(events)-1]
	if e.KeyID != sub.ID || len(e.Owners) != 2 || e.Origin != nil {
		t.Fatalf("the timer's session: %+v", e)
	}
	e.ID, e.Session, e.Workspace, e.KeyID, e.IdempotencyKey, e.RequestHash = "sc_"+old, old, old, "", "", ""
	if _, _, err := x.store.Append(e); err != nil {
		t.Fatal(err)
	}
	read := func(want int, when string) {
		t.Helper()
		if code, raw := with(t, x.env, reader.Key, "GET", "/api/v0/sessions/"+old, ""); code != want {
			t.Errorf("%s: %d %s, want %d", when, code, raw, want)
		}
	}
	lines := allowing(policy.Rule{Action: "read", On: "Session::*"})
	read(http.StatusNotFound, "with no line")
	x.lines(t, x.alice.key.ID, lines)
	read(http.StatusNotFound, "shared by the key that registered the timer")
	x.lines(t, sub.ID, lines)
	read(http.StatusOK, "shared by the key it asked with")
}

// An idempotency key hands back what it made to who may see that, and to nobody else.
func TestAnIdempotencyKeyHandsOverNoHiddenWorkspace(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	ref, machine := x.folderRef(t, t.TempDir())
	body := `{"folder_ref":"` + ref + `","machine":"` + machine + `","mode":"direct","idempotency_key":"ws_k1"}`
	var ws struct {
		ID string `json:"workspace"`
	}
	code, raw := with(t, x.env, x.alice.key.Key, "POST", "/api/v0/workspaces", body)
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &ws) != nil {
		t.Fatalf("%d %s", code, raw)
	}
	if code, raw := with(t, x.env, x.alice.key.Key, "POST", "/api/v0/sessions", `{"agent":"Painter","workspace":"`+ws.ID+`"}`); code != http.StatusCreated {
		t.Fatalf("%d %s", code, raw)
	}
	if code, raw := with(t, x.env, x.bob.key.Key, "POST", "/api/v0/workspaces", body); code != http.StatusConflict || strings.Contains(raw, ws.ID) {
		t.Errorf("Bob, with her key: %d %s", code, raw)
	}
	for _, bearer := range []string{x.alice.key.Key, token} {
		if code, raw := with(t, x.env, bearer, "POST", "/api/v0/workspaces", body); code != http.StatusCreated || !strings.Contains(raw, ws.ID) {
			t.Errorf("a retry by who sees it: %d %s", code, raw)
		}
	}
}

// A page of turns is cut from those the caller may read: each is full, and its cursor
// names one of them.
func TestAPageOfTurnsIsOfWhatItsReaderSees(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	var his []string
	for i := range 60 {
		who, turn := x.alice, fmt.Sprintf("t_%016x", i)
		if i%20 == 0 {
			who = x.bob
			his = append([]string{turn}, his...)
		}
		if _, _, err := x.store.Append(event.Event{ID: "ts_" + turn, Kind: event.TurnStarted, Time: x.at.Add(time.Duration(i) * time.Second), Session: who.session, Turn: turn}); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	before := ""
	for page := 1; ; page++ {
		var list TurnList
		code, raw := with(t, x.env, x.bob.key.Key, "GET", "/api/v0/turns?limit=2"+before, "")
		if code != http.StatusOK || json.Unmarshal([]byte(raw), &list) != nil || strings.Contains(raw, x.alice.session) {
			t.Fatalf("%d %s", code, raw)
		}
		started, last := 0, int64(0)
		for _, tr := range list.Turns {
			if tr.StartedSeq > 0 {
				started, last = started+1, tr.StartedSeq
				got = append(got, tr.ID)
			}
		}
		if list.NextBefore == nil {
			break
		}
		if started != 2 || *list.NextBefore != last {
			t.Fatalf("page %d holds %d, then before %d, its last %d", page, started, *list.NextBefore, last)
		}
		before = fmt.Sprintf("&before=%d", *list.NextBefore)
	}
	if !slices.Equal(got, his) {
		t.Errorf("Bob pages %v, want %v", got, his)
	}
}

// An automation that was removed is not there, whatever was shared of it.
func TestARemovedAutomationIsNotThere(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	x.added(t, token, gapScan, nil)
	x.lines(t, x.keyID(t), allowing(policy.Rule{Action: "read", On: "Automation::gap_scan"}))
	act := func() (int, string) {
		return with(t, x.env, x.bob.key.Key, "POST", "/api/v0/automations/gap_scan/runs", `{}`)
	}
	if code, raw := act(); code != http.StatusForbidden {
		t.Errorf("while it is there: %d %s", code, raw)
	}
	if code, raw := with(t, x.env, token, "DELETE", "/api/v0/automations/gap_scan", ""); code != http.StatusNoContent {
		t.Fatalf("%d %s", code, raw)
	}
	_, none := with(t, x.env, x.bob.key.Key, "POST", "/api/v0/automations/nobody/runs", `{}`)
	if code, raw := act(); code != http.StatusNotFound || raw != none {
		t.Errorf("once it is removed: %d %s", code, raw)
	}
}
