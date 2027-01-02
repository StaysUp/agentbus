package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/packages/packagestest"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// person is a key below the first, with an agent, a session of a turn on it, and an
// automation with a run, each with words of its own.
type person struct {
	key                             MadeKey
	agentName, autoName, word       string
	agent                           ids.AgentID
	session, turn, workspace        string
	run, runTurn, runSession, onRow string
}

// words are what tells of p's things in an answer. word is in a line of its key too.
func (p person) words() []string {
	return []string{p.key.ID, string(p.agent), p.agentName, p.autoName, p.word, p.session, p.turn, p.run, p.runTurn, p.runSession, p.onRow}
}

type sightEnv struct {
	*autoEnv
	alice, bob person
}

func newSightEnv(t *testing.T) *sightEnv {
	t.Helper()
	x := &sightEnv{autoEnv: newAutoEnv(t)}
	// The first key's own lines, as agentbus up writes them: they share nothing.
	x.lines(t, x.keyID(t), policy.Root())
	x.alice, x.bob = x.person(t, "alice", "Painter", "quokka"), x.person(t, "bob", "Mason", "axolotl")
	return x
}

// lines gives key id these lines, as the root.
func (x *sightEnv) lines(t *testing.T, id string, spec policy.Spec) KeyView {
	t.Helper()
	var k KeyView
	if _, raw := with(t, x.env, token, "GET", "/api/v0/keys/"+id, ""); json.Unmarshal([]byte(raw), &k) != nil {
		t.Fatal(raw)
	}
	b, _ := json.Marshal(spec)
	code, raw := with(t, x.env, token, "PATCH", "/api/v0/keys/"+id, fmt.Sprintf(`{"version":%d,"policy":%s}`, k.Version, b))
	if k = (KeyView{}); code != http.StatusOK || json.Unmarshal([]byte(raw), &k) != nil {
		t.Fatalf("lines: %d %s", code, raw)
	}
	return k
}

func (x *sightEnv) person(t *testing.T, name, agent, word string) person {
	t.Helper()
	k := keyWith(t, x.env, token, name, `"policy":{"forbid":[{"action":"getSession","on":"Session::`+word+`"}]}`)
	p := x.madeBy(t, k.Key, name, agent, word)
	p.key = k
	return p
}

// madeBy is one of each thing, made by who holds bearer: a key, or the turn of an agent.
func (x *sightEnv) madeBy(t *testing.T, bearer, name, agent, word string) person {
	t.Helper()
	p := person{agentName: agent, autoName: name + "_scan", word: word}
	p.agent = x.agentBy(t, bearer, agent)
	st := x.turnBy(t, bearer, `{"agent":"`+agent+`","prompt":"`+word+`"`+x.place(bearer)+`}`)
	p.session, p.turn = st.Session, st.Turn
	p.workspace = x.workspaceOf(t, p.session)
	file := strings.NewReplacer("gap_scan", p.autoName, "[Scout, Steward]", "["+agent+"]", "Scout", agent, "Steward", agent, "Daily gap scan", word).Replace(gapScan)
	x.added(t, bearer, file, nil)
	p.run = x.run(t, bearer, p.autoName, `{}`)
	step := x.theTurn(t, p.run, "scan")
	p.runTurn, p.runSession = step.Turn, step.Session
	code, on, raw := x.register(t, bearer, `{"event":"turn.completed","filter":{"session":"`+p.session+`"},"session":"`+p.runSession+`"}`)
	if code != http.StatusCreated {
		t.Fatalf("on: %d %s", code, raw)
	}
	p.onRow = on.ID
	return p
}

// place is where a first turn asked by bearer runs: for a turn's, which no runner took, the
// machine is named. It must work in a folder to name one.
func (x *sightEnv) place(bearer string) string {
	if !strings.HasPrefix(bearer, "tok_") {
		return ""
	}
	return `,"scratch":"own","on":"` + x.fr.Machine() + `"`
}

func (x *autoEnv) agentBy(t *testing.T, bearer, name string) ids.AgentID {
	t.Helper()
	code, raw := with(t, x.env, bearer, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"`+name+`","harness":"claude","access":"subscription","mode":"direct"}`))
	var a SavedAgent
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &a) != nil {
		t.Fatalf("save an agent: %d %s", code, raw)
	}
	return a.ID
}

func (x *sightEnv) turnBy(t *testing.T, bearer, body string) Started {
	t.Helper()
	code, raw := with(t, x.env, bearer, "POST", "/api/v0/turns", body)
	var st Started
	if code != http.StatusAccepted || json.Unmarshal([]byte(raw), &st) != nil {
		t.Fatalf("a turn: %d %s", code, raw)
	}
	return st
}

// narrowed are keys below bob whose lines would tell a hidden thing from one that is not
// there, were it asked by a word they did not send: of its name, of a level, and of one
// other name alone. Each names what is not there as it does Alice's.
func (x *sightEnv) narrowed(t *testing.T) map[string]string {
	t.Helper()
	var named, others []policy.Rule
	for _, l := range policy.Levels() {
		for _, on := range []string{"Agent::Pain**", "Agent::Nobo**", "Automation::alice_**", "Automation::nobody_**"} {
			named = append(named, policy.Rule{Action: l.String(), On: on})
		}
		others = append(others, policy.Rule{Action: l.String(), On: "Agent::Other"}, policy.Rule{Action: l.String(), On: "Automation::other"})
	}
	out := map[string]string{}
	for name, spec := range map[string]policy.Spec{
		"forbids the names": {Forbid: named},
		"forbids a read":    {Forbid: []policy.Rule{{Action: "read"}}},
		"forbids a write":   {Forbid: []policy.Rule{{Action: "write"}, {Action: "delete"}}},
		"allows others":     {Allow: others},
	} {
		b, _ := json.Marshal(spec)
		out[name] = keyWith(t, x.env, x.bob.key.Key, name, `"policy":`+string(b)).Key
	}
	return out
}

// thingOf is p's thing that the path of rt names, and one of that kind that is not there;
// "" when it names none.
func thingOf(rt route, p person) (id, none string) {
	switch {
	case rt.at == atRun:
		return p.run, "ar_0000000000000000"
	case rt.in == inPath:
		return p.session, "0000000000000000"
	case rt.in == inTurn:
		return p.turn, "t_0000000000000000"
	case rt.in == inWorkspace:
		return p.workspace, "ws_0000000000000000"
	case rt.op == "removeOn":
		return p.onRow, "on_0000000000000000"
	case rt.res == policy.Agent && strings.Contains(rt.path, "{id}"):
		return string(p.agent), "a_0000000000000000"
	case rt.res == policy.Automation && strings.Contains(rt.path, "{id}"):
		return p.autoName, "nobody_scan"
	case rt.res == policy.KeyType && strings.Contains(rt.path, "{id}"):
		return p.key.ID, "key_0000000000000000"
	}
	return "", ""
}

// bodyFor is a body rt takes as far as its thing is asked for.
func bodyFor(rt route) string {
	switch {
	case rt.op == "updateSession":
		return `{"title":"mine now"}`
	case rt.method != http.MethodGet:
		return `{}`
	}
	return ""
}

// Every route of the table, asked by Bob: of Alice's thing it answers what it answers
// of a thing that is not there, to the letter, and a list holds none of her words. The
// same holds for the turn of Bob's agent, and for keys whose lines are narrower
// (narrowed), whatever they are answered, and for each other pair an agent's sight of its
// maker's things stops short of. So a route added to the table is asked too.
func TestNoRouteTellsOfAnothersThings(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	a := x.alice
	asked, listed := 0, 0
	keys := x.narrowed(t)
	keys["bob"], keys["bob's agent"] = x.bob.key.Key, "tok_"+x.bob.turn
	type walk struct {
		bearer string
		of     person
	}
	walks := map[string]walk{}
	for who, bearer := range keys {
		walks[who] = walk{bearer, a}
	}
	// What a key above the maker made, and what another agent of the maker made by itself.
	walks["alice, of the root's"], walks["alice's agent, of the root's"] = walk{a.key.Key, x.root}, walk{"tok_" + x.painter.Turn, x.root}
	walks["alice's agent, of the other's"], walks["the other's, of alice's"] = walk{"tok_" + x.painter.Turn, x.easels}, walk{"tok_" + x.sketch.Turn, a}
	for who, w := range walks {
		bearer, a := w.bearer, w.of
		// It knows the ids of the keys above it, from its own row and from a refusal.
		var me KeyView
		if _, raw := with(t, x.env, bearer, "GET", "/api/v0/keys/me", ""); json.Unmarshal([]byte(raw), &me) != nil {
			t.Fatalf("%s: its own key: %s", who, raw)
		}
		wide := bearer == x.bob.key.Key || strings.HasPrefix(bearer, "tok_") || w.of.word != x.alice.word
		for _, rt := range routes {
			if rt.public || rt.self || rt.op == "streamEvents" { // a stream does not end: TestTheStreamTellsNothingOfAnothers
				continue
			}
			id, none := thingOf(rt, a)
			body := bodyFor(rt)
			if id == "" {
				_, raw := with(t, x.env, bearer, rt.method, pathOf(rt, "x"), body)
				listed++
				for _, w := range a.words() {
					if w != "" && !slices.Contains(me.Inherits, w) && strings.Contains(raw, w) {
						t.Errorf("%s: %s %s tells of %q: %.300s", who, rt.method, rt.path, w, raw)
					}
				}
				continue
			}
			asked++
			code, raw := with(t, x.env, bearer, rt.method, pathOf(rt, id), body)
			noCode, noRaw := with(t, x.env, bearer, rt.method, pathOf(rt, none), body)
			if code != noCode || strings.ReplaceAll(raw, id, none) != noRaw || wide && (raw != noRaw || code != http.StatusNotFound) {
				t.Errorf("%s: %s %s of theirs: %d %.200s\nof none: %d %.200s", who, rt.method, rt.path, code, raw, noCode, noRaw)
			}
		}
	}
	if asked < 25*len(walks) || listed < 30*len(walks) {
		t.Fatalf("%d asked, %d listed: the table changed under this test", asked, listed)
	}
	// All of it is there still, and the first key sees it.
	for _, path := range []string{"/api/v0/sessions/" + a.session, "/api/v0/agents/" + string(a.agent), "/api/v0/automations/" + a.autoName, "/api/v0/automations/runs/" + a.run, "/api/v0/turns/" + a.turn} {
		for _, bearer := range []string{token, a.key.Key} {
			if code, raw := with(t, x.env, bearer, "GET", path, ""); code != http.StatusOK || strings.Contains(raw, "mine now") {
				t.Errorf("GET %s: %d %s", path, code, raw)
			}
		}
	}
}

// What a body or a query names is held alike: Alice's agent, by its name and by its id,
// her session, her workspace and her automation are answered as ones that are not there.
func TestABodyThatNamesAnothersThing(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	a, b := x.alice, x.bob
	keys := x.narrowed(t)
	keys["bob"], keys["bob's agent"] = b.key.Key, "tok_"+b.turn
	bodies := []struct{ method, path, body string }{
		{"POST", "/api/v0/turns", `{"agent":"AGENT","prompt":"hi"}`},
		{"POST", "/api/v0/turns", `{"agent":"NAME","prompt":"hi"}`},
		{"POST", "/api/v0/turns", `{"session":"SESSION","prompt":"hi"}`},
		{"POST", "/api/v0/turns", `{"session":"SESSION","agent":"Mason","prompt":"hi"}`},
		{"POST", "/api/v0/turns", `{"session":"SESSION","command":"ls"}`},
		{"POST", "/api/v0/sessions", `{"agent":"NAME"}`},
		{"POST", "/api/v0/sessions", `{"agent":"AGENT"}`},
		{"POST", "/api/v0/sessions", `{"agent":"Mason","workspace":"PLACE"}`},
		{"POST", "/api/v0/workspaces", `{"mode":"direct","folders_of":{"workspace":"PLACE"}}`},
		{"POST", "/api/v0/workspaces", `{"agent":"AGENT","folder_ref":"fld_0000000000000000","machine":"con_0000000000000000"}`},
		{"POST", "/api/v0/events", `{"kind":"x.p.n","session":"SESSION"}`},
		{"POST", "/api/v0/ons", `{"event":"turn.completed","filter":{"session":"SESSION"},"session":"` + b.session + `"}`},
		{"POST", "/api/v0/ons", `{"event":"turn.completed","filter":{"session":"` + b.session + `"},"session":"SESSION"}`},
		{"POST", "/api/v0/ons", `{"every":"1h","key":"bob","turn":{"session":"SESSION","prompt":"hi"}}`},
		{"POST", "/api/v0/ons", `{"every":"1h","key":"bob","turn":{"agent":"NAME","prompt":"hi"}}`},
		{"GET", "/api/v0/turns?session=SESSION", ""},
		{"GET", "/api/v0/ons?session=SESSION", ""},
		{"GET", "/api/v0/automations/runs?automation=AUTO", ""},
		{"GET", "/api/v0/turns/" + b.turn + "/tools?session=SESSION", ""},
	}
	// A dry run, of a file that names one in a step or as what it needs, by a schedule and by a call.
	for _, starts := range []string{"schedule: {every: 1h}", "call: {}"} {
		for _, step := range []string{"uses: ask_agent\n    with: {agent: AGENT, prompt: hi}", "uses: ask_agent\n    with: {agent: NAME, prompt: hi}",
			"uses: call_api\n    with: {method: POST, path: /api/v0/automations/AUTO/runs}", "uses: call_api\n    with: {method: POST, path: /api/v0/turns, body: {session: \"SESSION\", prompt: hi}}",
			"uses: call_api\n    with: {method: DELETE, path: /api/v0/agents/AGENT}"} {
			for _, needs := range []string{"AGENT", "NAME"} {
				file, _ := json.Marshal("kind: automation\npackage: probe\nversion: 1\ntitle: Probe\ndescription: Probe\nneeds: {agents: [" + needs + "]}\non: {" + starts + "}\nsteps:\n  - id: ask\n    " + step + "\n")
				bodies = append(bodies, struct{ method, path, body string }{"POST", "/api/v0/automations", `{"dry_run":true,"file":` + string(file) + `}`})
			}
		}
	}
	hers := strings.NewReplacer("AGENT", string(a.agent), "NAME", a.agentName, "SESSION", a.session, "PLACE", a.workspace, "AUTO", a.autoName)
	nobodys := strings.NewReplacer("AGENT", "a_0000000000000000", "NAME", "Nobody", "SESSION", "0000000000000000", "PLACE", "ws_0000000000000000", "AUTO", "nobody_scan")
	back := strings.NewReplacer(string(a.agent), "a_0000000000000000", a.agentName, "Nobody", a.session, "0000000000000000", a.autoName, "nobody_scan", "Pain**", "Nobo**", "alice_**", "nobody_**")
	planned := 0
	before := x.list(t)
	for _, c := range bodies {
		for who, bearer := range keys {
			code, raw := with(t, x.env, bearer, c.method, hers.Replace(c.path), hers.Replace(c.body))
			noCode, noRaw := with(t, x.env, bearer, c.method, nobodys.Replace(c.path), nobodys.Replace(c.body))
			// An answer may quote what was sent.
			if code != noCode || back.Replace(raw) != noRaw || c.method == "POST" && code < 300 && !strings.Contains(c.body, "dry_run") {
				t.Errorf("%s: %s %s %s: %d %s\nof none: %d %s", who, c.method, c.path, c.body, code, raw, noCode, noRaw)
			}
			if strings.Contains(raw, `"valid":true`) {
				planned++
			}
		}
	}
	if planned < 10 {
		t.Errorf("%d dry runs were read to their end: the files are refused before anything is asked", planned)
	}
	if after := x.list(t); len(after) != len(before) {
		t.Errorf("%d ons, were %d", len(after), len(before))
	}
	// A key used by Alice hands Bob nothing of hers.
	const sent = `{"agent":"NAME","prompt":"hi","idempotency_key":"k1"}`
	x.turnBy(t, a.key.Key, hers.Replace(sent))
	if code, raw := with(t, x.env, b.key.Key, "POST", "/api/v0/turns", hers.Replace(sent)); code != http.StatusConflict || strings.Contains(raw, "t_") {
		t.Errorf("her idempotency key: %d %s", code, raw)
	}
}

// The stream sends Bob every event of his own and none of Alice's, though both are
// written while it is open.
func TestTheStreamTellsNothingOfAnothers(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	seen := func(p person, bearer string) string {
		kind := event.Kind("x.end." + p.key.Name) // the last one, in a session of its own
		if _, _, err := x.store.Append(event.Event{ID: queue.NewID("evt_"), Kind: kind, Session: p.session, Time: x.at}); err != nil {
			t.Fatal(err)
		}
		return streamUntil(t, x.env, bearer, string(kind))
	}
	alice, root := seen(x.alice, x.alice.key.Key), seen(x.alice, token)
	bob := seen(x.bob, x.bob.key.Key)
	for _, w := range x.alice.words() {
		if strings.Contains(bob, w) {
			t.Errorf("Bob's stream holds %q", w)
		}
		if w != x.alice.word && w != x.alice.agentName && (!strings.Contains(alice, w) || !strings.Contains(root, w)) {
			t.Errorf("Alice's or the first key's stream lacks %q", w)
		}
	}
	for _, w := range []string{x.bob.session, x.bob.turn, x.bob.run} {
		if !strings.Contains(bob, w) {
			t.Errorf("Bob's stream lacks his own %q", w)
		}
	}
}

// Sharing is a line with an on, on the key that made the thing, for the actions it
// names. One with no on, or on another key, shares nothing; and a line below refuses.
func TestAKeySharesByALine(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	team := keyWith(t, x.env, token, "team a", "")
	ann, ben := keyWith(t, x.env, team.Key, "ann", ""), keyWith(t, x.env, team.Key, "ben", "")
	shared := string(x.agentBy(t, team.Key, "Shared"))
	x.agentBy(t, ann.Key, "Private")
	sess := x.turnBy(t, team.Key, `{"agent":"Shared","prompt":"plan"}`)
	reads := func(who MadeKey) int {
		code, _ := with(t, x.env, who.Key, "GET", "/api/v0/agents/"+shared, "")
		return code
	}
	names := func(who MadeKey) (out []string) {
		var l AgentList
		if _, raw := with(t, x.env, who.Key, "GET", "/api/v0/agents", ""); json.Unmarshal([]byte(raw), &l) != nil {
			t.Fatal(raw)
		}
		for _, ag := range l.Agents {
			out = append(out, ag.Name)
		}
		return out
	}
	if reads(ann) != http.StatusNotFound || len(names(ben)) != 0 {
		t.Errorf("before a line: %d, %v", reads(ann), names(ben))
	}
	// Levels alone share nothing.
	x.lines(t, team.ID, policy.Root())
	if reads(ann) != http.StatusNotFound {
		t.Errorf("a line with no on shares: %d", reads(ann))
	}
	// On a key that did not make it, neither.
	mine := policy.Root()
	mine.Allow = append(mine.Allow, policy.Rule{Action: "read", On: "Agent::**"})
	x.lines(t, ben.ID, mine)
	if reads(ben) != http.StatusNotFound {
		t.Errorf("Ben's own line shows it to him: %d", reads(ben))
	}
	lines := policy.Root()
	lines.Allow = append(lines.Allow, policy.Rule{Action: "read", On: "Agent::**"}, policy.Rule{Action: "startTurn", On: "Agent::**"}, policy.Rule{Action: "read", On: "Session::*"})
	x.lines(t, team.ID, lines)
	for who, want := range map[*MadeKey][]string{&ann: {"Shared", "Private"}, &ben: {"Shared"}, &x.bob.key: {"Mason"}} {
		if got := names(*who); !slices.Equal(got, want) {
			t.Errorf("%s lists %v, want %v", who.Name, got, want)
		}
	}
	// Both ask it, and each sees its own session alone, and the team's to read.
	mineOf := map[string]string{}
	for _, who := range []MadeKey{ann, ben} {
		mineOf[who.Name] = x.turnBy(t, who.Key, `{"agent":"Shared","prompt":"hi"}`).Session
		if code, raw := with(t, x.env, who.Key, "GET", "/api/v0/sessions/"+sess.Session, ""); code != http.StatusOK {
			t.Errorf("%s reads the team's session: %d %s", who.Name, code, raw)
		}
		// It is there for them, so an act on it is a refusal, and not an absence.
		if code, raw := with(t, x.env, who.Key, "POST", "/api/v0/turns/"+sess.Turn+"/stop", ""); code != http.StatusForbidden || !strings.Contains(raw, `"action":"stopTurn"`) {
			t.Errorf("%s stops the team's turn: %d %s", who.Name, code, raw)
		}
		if code, raw := with(t, x.env, who.Key, "DELETE", "/api/v0/agents/"+shared, ""); code != http.StatusForbidden {
			t.Errorf("%s removes the team's agent: %d %s", who.Name, code, raw)
		}
	}
	if code, _ := with(t, x.env, ben.Key, "GET", "/api/v0/sessions/"+mineOf["ann"], ""); code != http.StatusNotFound {
		t.Errorf("Ben reads Ann's session with the shared agent: %d", code)
	}
	if code, _ := with(t, x.env, team.Key, "GET", "/api/v0/sessions/"+mineOf["ann"], ""); code != http.StatusOK {
		t.Errorf("the team's key does not see below it: %d", code)
	}
	x.lines(t, ann.ID, policy.Spec{Forbid: []policy.Rule{{Action: "read", On: "Agent::Shared"}}})
	if reads(ann) != http.StatusForbidden {
		t.Errorf("a line that refuses, on a shared agent: %d", reads(ann))
	}
}

// What a line skips by name is not there for who the line shows the rest to: it is asked by
// its name, and never again by its id.
func TestAThingALineSkipsIsNotThere(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	team := keyWith(t, x.env, token, "team a", "")
	ann := keyWith(t, x.env, team.Key, "ann", "")
	but := keyWith(t, x.env, token, "but one", `"policy":{"allow":[{"action":"read"},{"action":"write"},{"action":"read","on":"Tree::`+team.ID+`","except":["Agent::Kept"]},{"action":"startTurn","on":"Tree::`+team.ID+`","except":["Agent::Kept"]}]}`)
	kept, open := string(x.agentBy(t, team.Key, "Kept")), string(x.agentBy(t, team.Key, "Public"))
	lines := policy.Root()
	lines.Allow = append(lines.Allow, policy.Rule{Action: "read", On: "Agent::*", Except: []string{"Agent::Kept"}}, policy.Rule{Action: "startTurn", On: "Agent::*", Except: []string{"Agent::Kept"}})
	x.lines(t, team.ID, lines)
	for _, who := range []MadeKey{ann, but} {
		for id, want := range map[string]int{kept: http.StatusNotFound, open: http.StatusOK} {
			if code, raw := with(t, x.env, who.Key, "GET", "/api/v0/agents/"+id, ""); code != want {
				t.Errorf("%s reads %s: %d %s, want %d", who.Name, id, code, raw, want)
			}
		}
		if _, raw := with(t, x.env, who.Key, "GET", "/api/v0/agents", ""); strings.Contains(raw, "Kept") || !strings.Contains(raw, "Public") {
			t.Errorf("%s lists %s", who.Name, raw)
		}
		for _, agent := range []string{"Kept", kept} {
			if code, raw := with(t, x.env, who.Key, "POST", "/api/v0/turns", `{"agent":"`+agent+`","prompt":"hi"}`); code != http.StatusBadRequest {
				t.Errorf("%s asks %s: %d %s", who.Name, agent, code, raw)
			}
		}
		x.turnBy(t, who.Key, `{"agent":"Public","prompt":"hi"}`)
	}
}

// A key a share skips by its name is not there either, for one that may do everything else.
func TestAKeyALineSkipsIsNotThere(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	team := keyWith(t, x.env, token, "team a", "")
	ann := keyWith(t, x.env, team.Key, "ann", "")
	lines := policy.Root()
	lines.Allow = append(lines.Allow, policy.Rule{Action: "getKey", On: "Key::*", Except: []string{"Key::kept"}})
	x.lines(t, team.ID, lines)
	for name, want := range map[string]int{"kept": http.StatusNotFound, "open": http.StatusOK} {
		id := keyWith(t, x.env, team.Key, name, "").ID
		for _, path := range []string{"", "/made"} {
			if code, raw := with(t, x.env, ann.Key, "GET", "/api/v0/keys/"+id+path, ""); code != want {
				t.Errorf("%s%s: %d %s, want %d", name, path, code, raw, want)
			}
		}
	}
}

// Whose a thing is when its key is in the middle, has ended, or was never recorded.
func TestWhoseAThingIs(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	mid := keyWith(t, x.env, x.alice.key.Key, "mid", "")
	x.agentBy(t, mid.Key, "Deep")
	low := x.turnBy(t, mid.Key, `{"agent":"Deep","prompt":"hi"}`).Session
	record := func(id string, e event.Event) {
		e.ID, e.Session, e.Workspace = "sc_"+id, id, "ws_"+id
		if e.Kind = event.SessionCreated; true {
			if _, err := x.store.AppendOnce(e); err != nil {
				t.Fatal(err)
			}
		}
	}
	record("s_nokey", event.Event{})
	record("s_firstturn", event.Event{})
	if _, _, err := x.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", AgentID: x.alice.agent, AgentBox: "asker", Folder: "/f", Session: "s_firstturn", Prompt: "hi"}, queue.Links{KeyID: x.alice.key.ID}); err != nil {
		t.Fatal(err)
	}
	sees := func(bearer, session string) bool {
		code, _ := with(t, x.env, bearer, "GET", "/api/v0/sessions/"+session, "")
		_, list := with(t, x.env, bearer, "GET", "/api/v0/sessions", "")
		if (code == http.StatusOK) != strings.Contains(list, `"id":"`+session+`"`) {
			t.Errorf("%s: alone %d, and the list says otherwise", session, code)
		}
		return code == http.StatusOK
	}
	check := func(when string, bearer, session string, want bool) {
		t.Helper()
		if got := sees(bearer, session); got != want {
			t.Errorf("%s: seen %v, want %v", when, got, want)
		}
	}
	check("a key in the middle, from above", x.alice.key.Key, low, true)
	check("from a key beside", x.bob.key.Key, low, false)
	check("the agent's own key above it", mid.Key, low, true)
	check("the key below does not see up", mid.Key, x.alice.session, false)
	check("no key recorded, the first key", token, "s_nokey", true)
	check("no key recorded, another", x.alice.key.Key, "s_nokey", false)
	check("the first turn's key", x.alice.key.Key, "s_firstturn", true)
	check("beside the first turn's key", x.bob.key.Key, "s_firstturn", false)
	if code, raw := with(t, x.env, token, "DELETE", "/api/v0/keys/"+mid.ID, ""); code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", code, raw)
	}
	check("made by a key that ended, from above", x.alice.key.Key, low, true)
	check("made by a key that ended, beside", x.bob.key.Key, low, false)
}

// A workspace on a folder is held by its sessions: Bob opens none in the one Alice works
// in by its id, and reads it not.
func TestAnothersWorkspaceIsNotThere(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	ref, machine := x.folderRef(t, t.TempDir())
	ws := x.makeWorkspace(t, ref, machine, false)
	open := func(bearer, agent, in string) (int, string) {
		return with(t, x.env, bearer, "POST", "/api/v0/sessions", `{"agent":"`+agent+`","workspace":"`+in+`"}`)
	}
	if code, raw := open(x.alice.key.Key, "Painter", ws); code != http.StatusCreated {
		t.Fatalf("Alice opens one: %d %s", code, raw)
	}
	code, raw := open(x.bob.key.Key, "Mason", ws)
	if noCode, none := open(x.bob.key.Key, "Mason", "ws_0000000000000000"); code != http.StatusNotFound || code != noCode || raw != none {
		t.Errorf("Bob opens one there: %d %s, of none: %d %s", code, raw, noCode, none)
	}
	if _, raw := with(t, x.env, x.bob.key.Key, "GET", "/api/v0/workspaces", ""); strings.Contains(raw, ws) {
		t.Errorf("Bob lists it: %s", raw)
	}
}

// A timer asks as its key sees when it is due: once a session is shared no more, it
// starts no turn there.
func TestATimerLosesASessionNoLongerShared(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	shared := x.turnBy(t, token, `{"agent":"Writer","prompt":"hi"}`).Session
	share := policy.Root()
	share.Allow = append(share.Allow, policy.Rule{Action: "startTurn", On: "Agent::Writer"})
	agentAlone := share.Clone()
	share.Allow = append(share.Allow, policy.Rule{Action: "write", On: "Session::" + shared}, policy.Rule{Action: "read", On: "Session::" + shared})
	x.lines(t, x.keyID(t), share)
	on := x.made(t, x.bob.key.Key, `{"every":"1h","key":"bob","turn":{"session":"`+shared+`","prompt":"again"}}`).ID
	if n := x.after(t, time.Hour); n != 1 || len(x.turns(t, on)) != 1 {
		t.Fatalf("while it is shared: %d turns", n)
	}
	// The turns there end, so none holds the next one back.
	for _, turn := range x.openTurns(t) {
		if j := turnJob(t, x.env, turn); j.Session == shared {
			if _, err := x.q.Cancel(queue.DefaultTeam, j.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n := x.after(t, time.Hour); n != 1 {
		t.Fatalf("while it is shared, again: %d turns", n)
	}
	for _, j := range x.turns(t, on) {
		if j.State == queue.Queued {
			if _, err := x.q.Cancel(queue.DefaultTeam, j.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	x.lines(t, x.keyID(t), agentAlone)
	if n := x.after(t, time.Hour); n != 0 || len(x.turns(t, on)) != 2 {
		t.Errorf("once it is not: %d turns", n)
	}
}

// A key with no list that is given a share is told what goes with it, and it is not refused.
func TestAFirstShareSaysWhatGoes(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	share := policy.Rule{Action: "read", On: "Agent::Painter"}
	k := x.lines(t, x.alice.key.ID, policy.Spec{Allow: []policy.Rule{share}})
	if len(k.Warnings) != 1 || !strings.Contains(k.Warnings[0], "Now it may do only what these lines say") {
		t.Errorf("a share alone: %q", k.Warnings)
	}
	x.lines(t, x.alice.key.ID, policy.Spec{})
	all := policy.Root()
	all.Allow = append(all.Allow, share)
	if k := x.lines(t, x.alice.key.ID, all); len(k.Warnings) != 0 {
		t.Errorf("with every level: %q", k.Warnings)
	}
}

// An agent that is asked reads the turn that asked it, with no line that shares it, and
// nothing else of the asker's: not the session, its list, its search or its other turns,
// nor the context of the turn's calls, which holds the turns before. The asker reads the
// session it opened, though another key's agent works in it, and the asked agent's key
// reads neither once that turn is over.
func TestTheAskedReadsTheTurnThatAsked(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	share := policy.Root()
	share.Allow = append(share.Allow, policy.Rule{Action: "startTurn", On: "Agent::Writer"})
	x.lines(t, x.keyID(t), share)
	// The session's first turn is over, and its second one asks.
	a, other := x.alice, x.alice.turn
	if _, err := x.q.Cancel(queue.DefaultTeam, turnJob(t, x.env, other).ID); err != nil {
		t.Fatal(err)
	}
	a.turn = x.turnBy(t, a.key.Key, `{"session":"`+a.session+`","prompt":"another"}`).Turn
	if code, raw := with(t, x.env, token, "GET", "/api/v0/turns/"+other, ""); code != http.StatusOK || !strings.Contains(raw, a.session) {
		t.Fatalf("another turn of the session: %d %s", code, raw)
	}
	st := x.turnBy(t, "tok_"+a.turn, `{"agent":"Writer","prompt":"look","scratch":"asker"}`)
	asked := "tok_" + st.Turn
	at := func(bearer, path string) int {
		code, _ := with(t, x.env, bearer, "GET", path, "")
		return code
	}
	turn := "/api/v0/turns/" + a.turn
	for path, want := range map[string]int{
		turn: http.StatusOK, turn + "/tools": http.StatusOK, turn + "/tools?session=" + a.session: http.StatusOK, turn + "/calls": http.StatusOK,
		turn + "/context": http.StatusNotFound, turn + "/processes": http.StatusNotFound, turn + "/calls/x": http.StatusNotFound,
		"/api/v0/turns/" + other: http.StatusNotFound, "/api/v0/turns/" + other + "/tools": http.StatusNotFound, "/api/v0/turns/" + a.runTurn: http.StatusNotFound,
		"/api/v0/sessions/" + a.session: http.StatusNotFound, "/api/v0/sessions/" + a.session + "/events": http.StatusNotFound,
		"/api/v0/sessions/" + a.session + "/search?q=quokka": http.StatusNotFound, "/api/v0/turns?session=" + a.session: http.StatusNotFound,
		"/api/v0/agents/" + string(a.agent): http.StatusNotFound, "/api/v0/sessions/" + st.Session: http.StatusOK,
	} {
		if got := at(asked, path); got != want {
			t.Errorf("the asked agent's turn, GET %s: %d, want %d", path, got, want)
		}
	}
	if code, raw := with(t, x.env, asked, "POST", turn+"/stop", ""); code != http.StatusNotFound {
		t.Errorf("it stops the turn that asked it: %d %s", code, raw)
	}
	for who, bearer := range map[string]string{"the asker's turn": "tok_" + a.turn, "its person": a.key.Key} {
		if got := at(bearer, "/api/v0/sessions/"+st.Session); got != http.StatusOK {
			t.Errorf("%s reads the session it opened: %d", who, got)
		}
	}
	if got := at(x.bob.key.Key, "/api/v0/sessions/"+st.Session); got != http.StatusNotFound {
		t.Errorf("Bob reads it: %d", got)
	}
	// Another turn of the same agent, asked by nobody, reads none of it.
	alone := "tok_" + x.turnBy(t, token, `{"agent":"Writer","prompt":"hi"}`).Turn
	if one, two := at(alone, turn), at(alone, "/api/v0/sessions/"+st.Session); one != http.StatusNotFound || two != http.StatusNotFound {
		t.Errorf("another turn of the asked agent: %d, %d", one, two)
	}
}
