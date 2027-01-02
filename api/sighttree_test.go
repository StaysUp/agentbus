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
	"github.com/staysup/agentbus/run"
)

// A line on a key's whole tree (policy/tree.go), over the API. Here Alice is a team: below
// her are Easel, an agent, and what it made by itself. Bob is another team, and Rook is an
// agent of the root.

// tellsAt says the field at path of raw, or of an item of a list on the way, is word: a row's
// own id, say, and not a text or another field that happens to hold it.
func tellsAt(raw, path, word string) bool {
	var v any
	return json.Unmarshal([]byte(raw), &v) == nil && fieldIs(v, strings.Split(path, "."), word)
}

func fieldIs(v any, path []string, word string) bool {
	switch v := v.(type) {
	case []any:
		return slices.ContainsFunc(v, func(x any) bool { return fieldIs(x, path, word) })
	case map[string]any:
		return len(path) > 0 && fieldIs(v[path[0]], path[1:], word)
	}
	return len(path) == 0 && v == word
}

// streamTells says stream holds an event of kind whose field at path is word.
func streamTells(stream string, kind event.Kind, path, word string) bool {
	return slices.ContainsFunc(strings.Split(stream, "\n"), func(line string) bool {
		data, ok := strings.CutPrefix(line, "data: ")
		return ok && tellsAt(data, "kind", string(kind)) && tellsAt(data, path, word)
	})
}

// onTree are lines for each action, on the tree of key.
func onTree(key string, actions ...string) (lines []policy.Rule) {
	for _, a := range actions {
		lines = append(lines, policy.Rule{Action: a, On: "Tree::" + key})
	}
	return lines
}

// keyOf is a key made by bearer with these allow lines, all it may do.
func (x *sightEnv) keyOf(t *testing.T, bearer, name string, allow ...policy.Rule) MadeKey {
	t.Helper()
	b, _ := json.Marshal(policy.Spec{Allow: allow})
	return keyWith(t, x.env, bearer, name, `"policy":`+string(b))
}

// readsSession says bearer reads the session, answered as one that is not there when it does not.
func (x *sightEnv) readsSession(t *testing.T, bearer, session string) bool {
	t.Helper()
	code, raw := with(t, x.env, bearer, "GET", "/api/v0/sessions/"+session, "")
	_, none := with(t, x.env, bearer, "GET", "/api/v0/sessions/0000000000000000", "")
	if code != http.StatusOK && (code != http.StatusNotFound || raw != none) {
		t.Errorf("the session is not read, and not as one that is not there: %d %s", code, raw)
	}
	return code == http.StatusOK
}

// Every route of the table, asked with a line on the tree and without: with it each read
// tells of what is in the tree and each act is refused as of a thing that is there. Without
// it all is answered as of nothing. A list that is not here, and does not say it is open,
// fails, so a new one is asked too.
func TestEveryRouteFollowsALineOnATree(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	root := x.root.key.ID
	wide := x.keyOf(t, token, "auditor", onTree(root, "read", "getKey", "listKeys")...)
	blind := x.keyOf(t, token, "blind", policy.Rule{Action: "read"}, policy.Rule{Action: "getKey"}, policy.Rule{Action: "listKeys"})
	runs := x.keyOf(t, token, "runs", onTree(root, "read", "runAutomation")...)
	x.joined(t, x.alice.key.Key, box1)
	// What each list tells of a thing in the tree.
	type told struct {
		at string // where its row names it
		of func(p person) string
	}
	lists := map[string]*told{
		"listTurns":       {"turns.id", func(p person) string { return p.turn }},
		"listSessions":    {"sessions.id", func(p person) string { return p.session }},
		"listOns":         {"ons.id", func(p person) string { return p.onRow }},
		"listCosts":       {"costs.id", func(p person) string { return string(p.agent) }},
		"listAgents":      {"agents.id", func(p person) string { return string(p.agent) }},
		"listAutomations": {"automations.name", func(p person) string { return p.autoName }},
		"listRuns":        {"runs.id", func(p person) string { return p.run }},
		"listKeys":        {"keys.id", func(p person) string { return p.key.ID }},
		"listWorkspaces":  {"workspaces.workspace", func(p person) string { return p.workspace }},
		"listRunners":     {"runners.id", func(person) string { return box1 }},
		"getOwnKey":       nil, // its own row alone
		"streamEvents":    nil, // does not end: TestAStreamFollowsALineOnATree
	}
	part := func(rt route) bool { // names a part no test thing has
		return strings.Contains(rt.path, "{call}") || strings.Contains(rt.path, "{message}") || strings.Contains(rt.path, "{signin}") || strings.Contains(rt.path, "/files/{path}")
	}
	alice, easels := x.alice, x.easels
	alice.workspace = x.workspaceOf(t, x.painter.Session) // a scratch is no workspace to read
	easels.workspace = x.workspaceOf(t, x.sketch.Session)
	reads, acts := 0, 0
	for who, p := range map[string]person{"alice": alice, "easel": easels} {
		costTurn{id: p.turn + "c", session: p.session, agent: p.agent, acting: p.key.ID}.start(t, x.env).reply(t, x.env, 0, "m", 1)
		for _, rt := range routes {
			if rt.public || rt.self {
				continue
			}
			id, none := thingOf(rt, p)
			switch {
			case id == "" && (rt.level == policy.Read || rt.op == "listKeys") && rt.method == "GET" && !strings.Contains(rt.path, "{"):
				of, known := lists[rt.op]
				if !known && rt.open == "" {
					t.Errorf("%s %s is a list of things keys made, and not in this test", rt.method, rt.path)
				}
				if of == nil {
					continue
				}
				query := map[string]string{"listCosts": "?by=agent", "listWorkspaces": "?limit=1000"}[rt.op]
				asker := wide.Key
				if rt.op == "listAutomations" {
					asker = runs.Key // it lists those the asker may run
				}
				code, raw := with(t, x.env, asker, rt.method, rt.path+query, "")
				if code != http.StatusOK || !tellsAt(raw, of.at, of.of(p)) {
					t.Errorf("%s: %s with the line: %d %.300s", who, rt.op, code, raw)
				}
				if _, raw = with(t, x.env, blind.Key, rt.method, rt.path+query, ""); strings.Contains(raw, of.of(p)) && rt.op != "listRunners" {
					t.Errorf("%s: %s without it: %.300s", who, rt.op, raw)
				}
			case id == "":
			default:
				body := bodyFor(rt)
				code, raw := with(t, x.env, wide.Key, rt.method, pathOf(rt, id), body)
				if rt.level == policy.Read || rt.op == "getKey" || rt.op == "getKeyMade" {
					reads++
					if code == http.StatusForbidden || code == http.StatusNotFound && !part(rt) {
						t.Errorf("%s: %s %s with the line: %d %.300s", who, rt.method, rt.path, code, raw)
					}
				} else if acts++; code != http.StatusForbidden && rt.asks() != "getKey" {
					t.Errorf("%s: %s %s, an act, with a line to read: %d %.300s", who, rt.method, rt.path, code, raw)
				}
				code, raw = with(t, x.env, blind.Key, rt.method, pathOf(rt, id), body)
				if noCode, noRaw := with(t, x.env, blind.Key, rt.method, pathOf(rt, none), body); code != noCode || strings.ReplaceAll(raw, id, none) != noRaw {
					t.Errorf("%s: %s %s without the line: %d %.200s, of none: %d %.200s", who, rt.method, rt.path, code, raw, noCode, noRaw)
				}
			}
		}
	}
	if reads < 30 || acts < 20 {
		t.Errorf("%d reads, %d acts: the table changed under this test", reads, acts)
	}
	// Search, by the words of the turn costTurn started.
	search := "/api/v0/sessions/" + x.easels.session + "/search?q=go"
	if code, raw := with(t, x.env, wide.Key, "GET", search, ""); code != http.StatusOK || !tellsAt(raw, "hits.turn", x.easels.turn+"c") {
		t.Errorf("search with the line: %d %s", code, raw)
	}
	if code, raw := with(t, x.env, blind.Key, "GET", search, ""); code != http.StatusNotFound {
		t.Errorf("search without it: %d %s", code, raw)
	}
	// The names of things in other rows are told too.
	for path, named := range map[string][2]string{"/api/v0/costs?by=agent": {"costs.name", x.alice.agentName}, "/api/v0/automations/runs": {"runs.automation", x.easels.autoName}} {
		if _, raw := with(t, x.env, wide.Key, "GET", path, ""); !tellsAt(raw, named[0], named[1]) {
			t.Errorf("%s without the name %s: %s", path, named[1], raw)
		}
	}
}

// What a line names is what it lets its key do: stop here, and nothing else.
func TestALineOnATreeLetsWhatItNames(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	root := x.root.key.ID
	oncall := x.keyOf(t, token, "oncall", onTree(root, "read", "stopTurn")...)
	lead := x.keyOf(t, token, "lead", append(onTree(x.alice.key.ID, "read", "write"), policy.Rule{Action: "startTurn", On: "Agent::Nobody"})...)
	act := func(bearer, method, path, body string, want int) {
		t.Helper()
		if code, raw := with(t, x.env, bearer, method, path, body); code != want {
			t.Errorf("%s %s: %d %s, want %d", method, path, code, raw, want)
		}
	}
	act(oncall.Key, "POST", "/api/v0/turns/"+x.sketch.Turn+"/stop", "", http.StatusAccepted)
	act(oncall.Key, "POST", "/api/v0/turns", `{"session":"`+x.alice.session+`","prompt":"hi"}`, http.StatusForbidden)
	act(oncall.Key, "POST", "/api/v0/turns", `{"agent":"Painter","prompt":"hi"}`, http.StatusForbidden)
	act(oncall.Key, "PATCH", "/api/v0/sessions/"+x.alice.session, `{"title":"x"}`, http.StatusForbidden)
	act(oncall.Key, "DELETE", "/api/v0/agents/"+string(x.alice.agent), "", http.StatusForbidden)
	act(oncall.Key, "DELETE", "/api/v0/ons/"+x.alice.onRow, "", http.StatusForbidden)
	// Every write in one team, and nothing of another's.
	act(lead.Key, "POST", "/api/v0/turns", `{"session":"`+x.alice.session+`","prompt":"hi"}`, http.StatusAccepted)
	act(lead.Key, "PATCH", "/api/v0/sessions/"+x.easels.session, `{"title":"x"}`, http.StatusOK)
	act(lead.Key, "POST", "/api/v0/turns", `{"session":"`+x.bob.session+`","prompt":"hi"}`, http.StatusNotFound)
	act(lead.Key, "POST", "/api/v0/turns/"+x.bob.turn+"/stop", "", http.StatusNotFound)
	// A right over a tree changes no key and no agent there: that is for the key itself and
	// those above it, whatever a line says.
	boss := x.keyOf(t, token, "boss", onTree(root, "read", "permissions")...)
	act(boss.Key, "PATCH", "/api/v0/keys/"+x.alice.key.ID, `{"version":1,"policy":{}}`, http.StatusForbidden)
	act(boss.Key, "DELETE", "/api/v0/keys/"+x.alice.key.ID, "", http.StatusForbidden)
	act(boss.Key, "DELETE", "/api/v0/agents/"+string(x.alice.agent), "", http.StatusForbidden)
	// Nor its own lines: it takes a tree away from itself, and gives itself none.
	act(x.bob.key.Key, "PATCH", "/api/v0/keys/"+x.bob.key.ID, `{"version":1,"policy":{"allow":[{"action":"read","on":"Tree::`+root+`"}],"forbid":[{"action":"getSession","on":"Session::axolotl"}]}}`, http.StatusForbidden)
	if x.readsSession(t, x.bob.key.Key, x.alice.session) {
		t.Error("bob gave himself the root's tree")
	}
	// What he makes with such a line sees no more than he does.
	if low := x.keyOf(t, x.bob.key.Key, "low", onTree(root, "read")...); x.readsSession(t, low.Key, x.alice.session) || !strings.Contains(strings.Join(low.Warnings, "\n"), "allow[0].on: gives nothing now") {
		t.Errorf("a key bob made: %q", low.Warnings)
	}
}

// The ends, each asked at the next request: the line goes, the giver's own line goes, the
// giver ends and the named key ends. What any key is called ends nothing.
func TestALineOnATreeEnds(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		end  func(t *testing.T, x *sightEnv, mid, low MadeKey)
		code int // of low's read then
	}{
		"its line goes": {func(t *testing.T, x *sightEnv, _, low MadeKey) {
			x.lines(t, low.ID, policy.Spec{Allow: []policy.Rule{{Action: "read"}}})
		}, http.StatusNotFound},
		"the giver's line goes": {func(t *testing.T, x *sightEnv, mid, _ MadeKey) {
			x.lines(t, mid.ID, policy.Root())
		}, http.StatusNotFound},
		"the giver ends":     {func(t *testing.T, x *sightEnv, mid, _ MadeKey) { x.endsKey(t, mid.ID) }, http.StatusUnauthorized},
		"the named key ends": {func(t *testing.T, x *sightEnv, _, _ MadeKey) { x.endsKey(t, x.alice.key.ID) }, http.StatusNotFound},
		"its name goes": {func(t *testing.T, x *sightEnv, _, _ MadeKey) {
			execDB(t, x.jobsDB, `UPDATE api_keys SET name = 'alison' WHERE name = 'alice'`)
		}, http.StatusOK},
		"another live key has its name": {func(t *testing.T, x *sightEnv, _, _ MadeKey) {
			keyWith(t, x.env, x.bob.key.Key, "alice", "")
		}, http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := newSightEnv(t)
			mid := x.keyOf(t, token, "mid", append(policy.Root().Allow, onTree(x.keyID(t), "read")...)...)
			low := x.keyOf(t, mid.Key, "low", append(onTree(x.alice.key.ID, "read"), policy.Rule{Action: "createKey"})...)
			below := keyWith(t, x.env, low.Key, "below", "")
			if !x.readsSession(t, low.Key, x.alice.session) || x.readsSession(t, low.Key, x.bob.session) || x.readsSession(t, below.Key, x.alice.session) {
				t.Fatal("before: it reads alice's alone, and the key below it nothing")
			}
			c.end(t, x, mid, low)
			if code, raw := with(t, x.env, low.Key, "GET", "/api/v0/sessions/"+x.alice.session, ""); code != c.code {
				t.Errorf("after: %d %s, want %d", code, raw, c.code)
			}
		})
	}
}

// A tree is named by a key's id alone: a key and an agent with a line by a name are refused,
// wherever the line has it. An id of no live key is saved, and its maker told.
func TestATreeIsNamedByAnID(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	keyWith(t, x.env, x.bob.key.Key, "alice", "") // a second key of that name
	for field, lines := range map[string]string{
		"policy.allow[0].on":         `{"allow":[{"action":"read","on":"Tree::alice"}]}`,
		"policy.allow[0].except[0]":  `{"allow":[{"action":"read","except":["Tree::alice"]}]}`,
		"policy.forbid[0].on":        `{"forbid":[{"action":"read","on":"Tree::alice"}]}`,
		"policy.forbid[0].except[0]": `{"forbid":[{"action":"read","except":["Tree::alice"]}]}`,
	} {
		for path, body := range map[string]string{"/api/v0/keys": `{"name":"reader","policy":` + lines + `}`, "/api/v0/agents": `{"from":{"package":"claude"},"name":"Reader","policy":` + lines + `}`} {
			if code, raw := with(t, x.env, token, "POST", path, body); code != http.StatusBadRequest || !strings.Contains(raw, field) || !strings.Contains(raw, "takes a key's id") {
				t.Errorf("%s %s: %d %s", path, lines, code, raw)
			}
		}
	}
	none := x.keyOf(t, token, "of none", onTree("key_00000000000000a1", "read")...)
	if said := strings.Join(none.Warnings, "\n"); !strings.Contains(said, "allow[0].on: gives nothing now: no live key has that id") || x.readsSession(t, none.Key, x.alice.session) {
		t.Errorf("an id of no key: %q", none.Warnings)
	}
}

// A running turn keeps the lines it started with, as of any line: one given meanwhile is not
// its, and one taken away ends with the turn. The end of its key, and of the named one, ends
// the sight at once.
func TestARunningTurnAndALineOnATree(t *testing.T) {
	t.Parallel()
	for _, end := range []string{"the named key", "its own key"} {
		x := newMakerEnv(t)
		rook := agentKeyID(t, x.env, x.root.agent)
		x.finish(t, x.theTurn(t, x.bob.run, "scan"), "ok", "") // has the runner join
		starts := func(turn string) string {                   // its lines are pinned at the start
			t.Helper()
			a := x.takes(t, turn)
			if _, _, err := x.q.Start(x.runner, a.ID, a.Number, time.Minute); err != nil {
				t.Fatal(err)
			}
			return "tok_" + turn
		}
		before := starts(x.turnBy(t, token, `{"agent":"Rook","prompt":"hi"}`).Turn)
		x.lines(t, rook, policy.Spec{Allow: append(onTree(x.alice.key.ID, "read"), policy.Rule{Action: "startTurn"})})
		if x.readsSession(t, before, x.alice.session) {
			t.Error("a turn that ran before the line was added has it")
		}
		tok := starts(x.turnBy(t, token, `{"agent":"Rook","prompt":"hi"}`).Turn)
		if !x.readsSession(t, tok, x.easels.session) {
			t.Fatal("the next turn has not")
		}
		x.lines(t, rook, policy.Spec{})
		after := starts(x.turnBy(t, token, `{"agent":"Rook","prompt":"hi"}`).Turn)
		if !x.readsSession(t, tok, x.easels.session) || x.readsSession(t, after, x.easels.session) {
			t.Error("the line went: the running turn keeps it, and the next has none")
		}
		if end == "its own key" {
			x.endsKey(t, rook)
		} else {
			x.endsKey(t, x.alice.key.ID)
		}
		if code, raw := with(t, x.env, tok, "GET", "/api/v0/sessions/"+x.easels.session, ""); code != http.StatusNotFound {
			t.Errorf("%s ended, and the running turn reads on: %d %s", end, code, raw)
		}
	}
}

// An open stream follows the line from its next event: when it is added, when it goes, and
// when the named key ends, which changes no line of the stream's own key.
func TestAStreamFollowsALineOnATree(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	key := x.keyOf(t, token, "watch", policy.Rule{Action: "read"})
	req := x.req(t, "GET", "/api/v0/events", nil)
	chain, err := x.q.Chain(queue.DefaultTeam, key.ID)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key.Key)
	c := x.api.callerFor(run.KeyGrant(x.api.grantOwner(), key.ID, key.Name, chain))
	tells := func() bool { // as the stream does for each page
		t.Helper()
		now, ok := x.api.keyAgain(req, c)
		if !ok {
			t.Fatal("the stream ended")
		}
		c = now
		data, _ := json.Marshal(event.Event{Kind: event.TurnStarted, Session: x.easels.session, Turn: x.easels.turn})
		_, told := x.api.eventsFor(c, "streamEvents").serves(data)
		return told
	}
	if tells() {
		t.Error("before the line")
	}
	tree := policy.Spec{Allow: onTree(x.alice.key.ID, "read")}
	x.lines(t, key.ID, tree)
	if !tells() {
		t.Error("the line was added, and the stream does not tell")
	}
	x.lines(t, key.ID, policy.Spec{})
	if tells() {
		t.Error("the line went, and the stream tells on")
	}
	x.lines(t, key.ID, tree)
	if !tells() {
		t.Error("the line came back")
	}
	x.endsKey(t, x.alice.key.ID)
	if tells() {
		t.Error("the named key ended, and the stream tells on")
	}

	// The same over the wire, for all that is there.
	wide := x.keyOf(t, token, "wide", onTree(x.root.key.ID, "read", "getKey")...)
	x.joined(t, x.bob.key.Key, box1)
	tellDue(t, x.env)
	if _, _, err := x.store.Append(event.Event{ID: "end_tree", Kind: "x.end.tree", Session: x.bob.session, Time: x.at}); err != nil {
		t.Fatal(err)
	}
	stream := streamUntil(t, x.env, wide.Key, "x.end.tree")
	for what, c := range map[string]struct {
		kind     event.Kind
		at, word string
	}{
		"a session":            {event.SessionCreated, "session", x.bob.session},
		"a run":                {event.AutomationRunStarted, "automation.run", x.bob.run},
		"an on":                {event.OnRegistered, "on.id", x.bob.onRow},
		"a key":                {event.KeyCreated, "key_id", x.bob.key.ID},
		"a machine":            {event.RunnerEnrolled, "runner", box1},
		"a turn, further down": {event.TurnAsked, "turn", x.easels.turn},
	} {
		if !streamTells(stream, c.kind, c.at, c.word) {
			t.Errorf("the stream with the line lacks %s, %s", what, c.word)
		}
	}
}

// A machine is read and changed as the line's action says. To take one over by a code is an
// approval: it needs approveMachine on the tree and, as every code does, with no on. The
// machine is the taker's key's then, and leaves the tree.
func TestMachinesFollowALineOnATree(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	alice := x.alice.key
	x.joined(t, alice.Key, box1)
	x.joined(t, x.bob.key.Key, box2)
	get := func(bearer, path string) (int, string) { return with(t, x.env, bearer, "GET", path, "") }
	do := func(bearer, method, path, body string, want int) {
		t.Helper()
		if code, raw := with(t, x.env, bearer, method, "/api/v0/runners/"+path, body); code != want {
			t.Errorf("%s %s: %d %s, want %d", method, path, code, raw, want)
		}
	}
	reader := x.keyOf(t, token, "reader", onTree(alice.ID, "read")...)
	if _, raw := get(reader.Key, "/api/v0/runners"); !tellsAt(raw, "runners.id", box1) || strings.Contains(raw, box2) || !strings.Contains(raw, `"record":null`) {
		t.Errorf("the machines of her tree alone: %s", raw)
	}
	do(reader.Key, "GET", box1, "", http.StatusOK)
	do(reader.Key, "GET", box2, "", http.StatusNotFound) // as one that never was
	_, his := get(reader.Key, "/api/v0/runners/"+box2)
	if _, none := get(reader.Key, "/api/v0/runners/con_00000000000000ff"); strings.ReplaceAll(his, box2, "con_00000000000000ff") != none {
		t.Errorf("another's machine is told from one that is not there: %s, %s", his, none)
	}
	do(reader.Key, "PUT", box1+"/labels/gpu", "", http.StatusForbidden)

	// Who reads every machine, but hers.
	not := keyWith(t, x.env, token, "not hers", `"policy":{"forbid":[{"action":"read","on":"Tree::`+x.alice.key.ID+`"}]}`)
	if _, raw := get(not.Key, "/api/v0/runners"); strings.Contains(raw, box1) || !tellsAt(raw, "runners.id", box2) {
		t.Errorf("all machines but hers: %s", raw)
	}

	labels := x.keyOf(t, token, "labels", append(onTree(alice.ID, "setMachineLabel"), policy.Rule{Action: "read"})...)
	do(labels.Key, "PUT", box1+"/labels/gpu", "", http.StatusOK)
	do(labels.Key, "PUT", box2+"/labels/gpu", "", http.StatusForbidden)
	do(labels.Key, "PUT", box1+"/turns-at-once", `{"turns_at_once":2}`, http.StatusForbidden)
	do(labels.Key, "POST", box1+"/remove", "", http.StatusForbidden)

	all := x.keyOf(t, token, "all", onTree(alice.ID, "permissions")...)
	do(all.Key, "PUT", box1+"/turns-at-once", `{"turns_at_once":2}`, http.StatusOK)
	do(all.Key, "POST", "codes", `{"machine":"`+box1+`"}`, http.StatusForbidden) // no approval with no on
	plain := x.keyOf(t, token, "plain", policy.Rule{Action: "approveMachine"})
	do(plain.Key, "POST", "codes", `{"machine":"`+box1+`"}`, http.StatusNotFound)
	taker := x.keyOf(t, token, "taker", append(onTree(alice.ID, "approveMachine"), policy.Rule{Action: "approveMachine"})...)
	if code, _, raw := x.letIn(t, taker.Key, box1, box1); code != http.StatusCreated || x.ownerOf(t, box1) != taker.ID {
		t.Errorf("taken over: %d %s, now of %s", code, raw, x.ownerOf(t, box1))
	}
	do(alice.Key, "PUT", box1+"/labels/mine", "", http.StatusForbidden)
	do(all.Key, "PUT", box1+"/turns-at-once", `{"turns_at_once":3}`, http.StatusNotFound)
}

// A timer that names no session is its key's: a line on the tree tells of it, in the list
// and in the stream, and a line for another tree does not.
func TestTimersFollowALineOnATree(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	timer := func(p person) string {
		return x.made(t, p.key.Key, `{"every":"1h","key":"`+p.key.ID+`","turn":{"agent":"`+p.agentName+`","prompt":"look"}}`).ID
	}
	hers, his := timer(x.alice), timer(x.bob)
	tellDue(t, x.env)
	key := x.keyOf(t, token, "timers", onTree(x.alice.key.ID, "read")...)
	_, list := with(t, x.env, key.Key, "GET", "/api/v0/ons", "")
	if _, _, err := x.store.Append(event.Event{ID: "end_on", Kind: "x.end.on", Session: x.alice.session, Time: x.at}); err != nil {
		t.Fatal(err)
	}
	stream := streamUntil(t, x.env, key.Key, "x.end.on")
	if !tellsAt(list, "ons.id", hers) || !streamTells(stream, event.OnRegistered, "on.id", hers) {
		t.Errorf("hers is told in the list %v, in the stream %v", tellsAt(list, "ons.id", hers), streamTells(stream, event.OnRegistered, "on.id", hers))
	}
	if strings.Contains(list, his) || strings.Contains(stream, his) {
		t.Error("his is told")
	}
	if code, raw := with(t, x.env, key.Key, "DELETE", "/api/v0/ons/"+hers, ""); code != http.StatusForbidden {
		t.Errorf("removed by who may read: %d %s", code, raw)
	}
	// Her own key, whose list is on its own tree alone, still tells of it and removes it.
	x.lines(t, x.alice.key.ID, policy.Spec{Allow: onTree(x.alice.key.ID, "read", "delete")})
	if code, raw := with(t, x.env, x.alice.key.Key, "DELETE", "/api/v0/ons/"+hers, ""); code != http.StatusNoContent {
		t.Errorf("her own: %d %s", code, raw)
	}
}

// A timer starts an agent its key may ask by a line on a tree, asked anew each time it fires.
func TestATimerAsksByALineOnATree(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	may := onTree(x.alice.key.ID, "read", "startTurn")
	plain := []policy.Rule{{Action: "registerOn"}, {Action: "startTurn"}}
	key := x.keyOf(t, token, "nightly", append(may, plain...)...)
	x.made(t, key.Key, `{"every":"1h","key":"`+key.ID+`","turn":{"agent":"Painter","prompt":"look"}}`)
	if n := x.after(t, time.Hour); n != 1 {
		t.Errorf("with the line it started %d turns, want 1", n)
	}
	x.lines(t, key.ID, policy.Spec{Allow: plain})
	if n := x.after(t, time.Hour); n != 0 {
		t.Errorf("the line went, and it started %d", n)
	}
}

// A key's row lists the keys that were given sight over it, by their ids alone, to the key
// itself too. Who sees it by place is in inherits.
func TestAKeysRowSaysWhoSeesIt(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	team := x.keyOf(t, token, "zebra watcher", onTree(x.alice.key.ID, "read")...)
	org := x.keyOf(t, token, "giraffe watcher", policy.Rule{Action: "read", On: "Tree::" + x.root.key.ID, Except: []string{"Tree::" + x.bob.key.ID}})
	x.keyOf(t, x.bob.key.Key, "okapi", onTree(x.alice.key.ID, "read")...) // gives nothing
	seenBy := func(bearer, path string) []string {
		t.Helper()
		var k KeyView
		code, raw := with(t, x.env, bearer, "GET", path, "")
		if code != http.StatusOK || json.Unmarshal([]byte(raw), &k) != nil || k.SeenBy == nil {
			t.Fatalf("%s: %d %s", path, code, raw)
		}
		if strings.Contains(raw, "zebra") || strings.Contains(raw, "giraffe") {
			t.Errorf("the row tells more than an id: %s", raw)
		}
		return k.SeenBy
	}
	if got := seenBy(x.alice.key.Key, "/api/v0/keys/me"); !slices.Equal(got, []string{team.ID, org.ID}) {
		t.Errorf("alice's row: %v", got)
	}
	if got := seenBy("tok_"+x.easel.Turn, "/api/v0/keys/me"); !slices.Equal(got, []string{team.ID, org.ID}) {
		t.Errorf("her agent's: %v", got)
	}
	if got := seenBy(x.bob.key.Key, "/api/v0/keys/"+x.bob.key.ID); !slices.Equal(got, []string{org.ID}) {
		t.Errorf("bob's, whom an except leaves out: %v", got)
	}
	// One whose giver was narrowed to one action since is listed for that, and not once the
	// giver holds nothing of it.
	giver := x.keyOf(t, token, "giver", append(onTree(x.root.key.ID, "read"), policy.Rule{Action: "createKey"})...)
	low := x.keyOf(t, giver.Key, "low", onTree(x.alice.key.ID, "read")...)
	x.lines(t, giver.ID, policy.Spec{Allow: onTree(x.root.key.ID, "getTurn")})
	code, _ := with(t, x.env, low.Key, "GET", "/api/v0/turns/"+x.alice.turn, "")
	if got := seenBy(x.alice.key.Key, "/api/v0/keys/me"); code != http.StatusOK || !slices.Contains(got, low.ID) {
		t.Errorf("it reads her turn (%d), and her row says %v", code, got)
	}
	x.lines(t, giver.ID, policy.Spec{Allow: onTree(x.bob.key.ID, "read")})
	code, _ = with(t, x.env, low.Key, "GET", "/api/v0/turns/"+x.alice.turn, "")
	if got := seenBy(x.alice.key.Key, "/api/v0/keys/me"); code != http.StatusNotFound || slices.Contains(got, low.ID) {
		t.Errorf("it reads her turn no more (%d), and her row says %v", code, got)
	}
	x.endsKey(t, giver.ID)
	x.endsKey(t, team.ID)
	if got := seenBy(x.alice.key.Key, "/api/v0/keys/me"); !slices.Equal(got, []string{org.ID}) {
		t.Errorf("after one ended: %v", got)
	}
	// One that sees it by its place is above it, whatever its lines say.
	x.lines(t, x.alice.key.ID, policy.Spec{Allow: append(policy.Root().Allow, onTree(x.alice.key.ID, "read")...)})
	if got := seenBy("tok_"+x.easel.Turn, "/api/v0/keys/me"); !slices.Equal(got, []string{org.ID}) {
		t.Errorf("her agent's, and she names her own tree: %v", got)
	}
	// The first list of a key takes the rest away, and its maker is told.
	if k := x.lines(t, x.bob.key.ID, policy.Spec{Allow: onTree(x.alice.key.ID, "read")}); len(k.Warnings) != 1 || !strings.Contains(k.Warnings[0], "write, delete, send, permissions") {
		t.Errorf("the warnings: %q", k.Warnings)
	}
}

// A root's own line on a tree holds for it: it sees all, and its lines are asked whose a
// thing is.
func TestARootsForbidOnATree(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	lines := policy.Root()
	lines.Forbid = []policy.Rule{{Action: "read", On: "Tree::" + x.alice.key.ID}}
	x.lines(t, x.keyID(t), lines)
	for path, want := range map[string]int{"/api/v0/sessions/" + x.alice.session: http.StatusForbidden, "/api/v0/agents/" + string(x.alice.agent): http.StatusForbidden,
		"/api/v0/automations/" + x.alice.autoName: http.StatusForbidden, "/api/v0/automations/runs/" + x.alice.run: http.StatusForbidden, "/api/v0/sessions/" + x.bob.session: http.StatusOK} {
		if code, raw := with(t, x.env, token, "GET", path, ""); code != want {
			t.Errorf("%s: %d %s, want %d", path, code, raw, want)
		}
	}
	if _, raw := with(t, x.env, token, "GET", "/api/v0/turns", ""); strings.Contains(raw, x.alice.turn) || !tellsAt(raw, "turns.id", x.bob.turn) {
		t.Errorf("the turns: %s", raw)
	}
}

// Scout, with the actions its package lists, each on the root's tree, reads a turn that
// another agent opened by itself. The tool server is nothing a key made, so mcp needs a line
// with no on: without it the agent has no tools.
func TestScoutReadsWhatAnotherAgentOpened(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	root := x.root.key.ID
	p, ok := x.api.cfg.Packages.Get("agent", "gap_scout")
	if !ok {
		t.Fatal("no gap_scout among the packages")
	}
	var lines []policy.Rule
	for _, r := range p.Lines().Allow {
		lines = append(lines, policy.Rule{Action: r.Action, On: "Tree::" + root})
	}
	if len(lines) < 9 {
		t.Fatalf("its lines: %v", lines)
	}
	scout := agentKeyID(t, x.env, x.root.agent) // Rook stands for it
	x.lines(t, scout, policy.Spec{Allow: lines})
	tok := "tok_" + x.rook.Turn
	for _, path := range []string{"/api/v0/turns/" + x.easels.turn, "/api/v0/turns/" + x.easels.turn + "/record", "/api/v0/turns/" + x.easels.turn + "/tools", "/api/v0/turns/" + x.easels.turn + "/calls"} {
		if code, raw := with(t, x.env, tok, "GET", path, ""); code != http.StatusOK {
			t.Errorf("GET %s: %d %s", path, code, raw)
		}
	}
	if _, raw := with(t, x.env, tok, "GET", "/api/v0/turns?limit=1000", ""); !tellsAt(raw, "turns.id", x.easels.turn) || !tellsAt(raw, "turns.id", x.bob.turn) {
		t.Errorf("its list: %.500s", raw)
	}
	for _, c := range [][3]string{{"POST", "/api/v0/turns/" + x.easels.turn + "/stop", ""}, {"POST", "/api/v0/turns", `{"agent":"Painter","prompt":"hi"}`}, {"DELETE", "/api/v0/agents/" + string(x.alice.agent), ""}} {
		if code, raw := with(t, x.env, tok, c[0], c[1], c[2]); code != http.StatusForbidden {
			t.Errorf("%s %s: %d %s", c[0], c[1], code, raw)
		}
	}
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if code, raw := with(t, x.env, tok, "POST", "/api/v0/mcp", list); code != http.StatusForbidden {
		t.Errorf("the tools, by a line on a tree: %d %s", code, raw)
	}
	x.lines(t, scout, policy.Spec{Allow: append(lines, policy.Rule{Action: "mcp"})})
	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"read_api","arguments":{"path":"/api/v0/turns/` + x.easels.turn + `"}}}`
	code, raw := with(t, x.env, tok, "POST", "/api/v0/mcp", call)
	var reply struct {
		Result struct{ Content []struct{ Text string } }
	}
	if code != http.StatusOK || json.Unmarshal([]byte(raw), &reply) != nil || len(reply.Result.Content) != 1 || !tellsAt(reply.Result.Content[0].Text, "turn.id", x.easels.turn) {
		t.Errorf("read_api, with mcp: %d %s", code, raw)
	}
}
