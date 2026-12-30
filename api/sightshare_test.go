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
	"github.com/staysup/agentbus/store"
)

func allowing(rules ...policy.Rule) policy.Spec {
	s := policy.Root()
	s.Allow = append(s.Allow, rules...)
	return s
}

// A session shared for reading takes no turn, no timer and no session beside it from who
// may only read it, though they may start its agent. One shared for its turns takes them,
// but for a line that forbids it there.
func TestASessionSharedToReadTakesNoTurn(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	root, bob := x.keyID(t), x.bob.key
	s := x.turnBy(t, token, `{"agent":"Writer","prompt":"hi"}`).Session
	agent := policy.Rule{Action: "startTurn", On: "Agent::Writer"}
	send := func(body string) (int, string) { return with(t, x.env, bob.Key, "POST", "/api/v0/turns", body) }
	turn, timer := `{"session":"`+s+`","prompt":"more"}`, `{"every":"1h","key":"bob","turn":{"session":"`+s+`","prompt":"more"}}`
	x.lines(t, root, allowing(agent, policy.Rule{Action: "read", On: "Session::" + s}))
	if code, raw := with(t, x.env, bob.Key, "GET", "/api/v0/sessions/"+s, ""); code != http.StatusOK {
		t.Fatalf("it is shared to read: %d %s", code, raw)
	}
	if code, raw := send(turn); code != http.StatusForbidden || !strings.Contains(raw, `"action":"startTurn"`) {
		t.Errorf("a turn in it: %d %s", code, raw)
	}
	// A timer is asked for registerOn there too, so that alone is shared here.
	x.lines(t, root, allowing(agent, policy.Rule{Action: "read", On: "Session::" + s}, policy.Rule{Action: "registerOn", On: "Session::" + s}))
	if code, raw := with(t, x.env, bob.Key, "POST", "/api/v0/ons", timer); code != http.StatusForbidden || !strings.Contains(raw, `"action":"startTurn"`) {
		t.Errorf("a timer in it: %d %s", code, raw)
	}
	x.lines(t, root, allowing(agent, policy.Rule{Action: "write", On: "Session::*"}))
	if code, raw := send(turn); code != http.StatusAccepted {
		t.Errorf("shared for writing: %d %s", code, raw)
	}
	for where, id := range map[string]string{"on their own key": bob.ID, "on the key that shares": root} {
		spec := policy.Spec{}
		if id == root {
			spec = allowing(agent, policy.Rule{Action: "write", On: "Session::*"})
		}
		plain := spec.Clone()
		spec.Forbid = []policy.Rule{{Action: "startTurn", On: "Session::" + s}}
		x.lines(t, id, spec)
		if code, raw := send(turn); code != http.StatusForbidden {
			t.Errorf("a line %s forbids it: %d %s", where, code, raw)
		}
		x.lines(t, id, plain)
	}
}

// In a session of its own a key's turns are decided by its agent alone, as before 0.8.1: a
// key whose lines name only agents sends there, and a line on startTurn that names a
// session does nothing.
func TestAKeysOwnSessionTakesItsTurns(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	b := x.bob
	for name, spec := range map[string]policy.Spec{
		"lines that name only agents": {Allow: []policy.Rule{{Action: "startTurn", On: "Agent::Mason"}}},
		"a forbid that names it":      {Forbid: []policy.Rule{{Action: "startTurn", On: "Session::" + b.session}}},
	} {
		x.lines(t, b.key.ID, spec)
		if code, raw := with(t, x.env, b.key.Key, "POST", "/api/v0/turns", `{"session":"`+b.session+`","prompt":"more"}`); code != http.StatusAccepted {
			t.Errorf("%s: %d %s", name, code, raw)
		}
	}
}

// Every act of the table, on a thing shared to read: each is refused, with 403, as the
// thing is there. A route added to the table is asked too, and so is each body that
// names such a thing.
func TestWhatIsSharedToReadTakesNoAct(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	r := x.person(t, "team", "Shared", "wombat")
	below := keyWith(t, x.env, r.key.Key, "below", "")
	x.agentBy(t, below.Key, "Mine")
	own := x.turnBy(t, below.Key, `{"agent":"Mine","prompt":"hi"}`)
	ref, machine := x.folderRef(t, t.TempDir())
	place := x.makeWorkspace(t, ref, machine, false)
	if code, raw := with(t, x.env, r.key.Key, "POST", "/api/v0/sessions", `{"agent":"Shared","workspace":"`+place+`"}`); code != http.StatusCreated {
		t.Fatalf("a session on a folder: %d %s", code, raw)
	}
	x.lines(t, r.key.ID, allowing(policy.Rule{Action: "read", On: "Agent::**"}, policy.Rule{Action: "read", On: "Session::**"}, policy.Rule{Action: "read", On: "Automation::**"}))
	acts, reads := 0, 0
	for who, bearer := range map[string]string{"a key": below.Key, "its agent": "tok_" + own.Turn} {
		for _, rt := range routes {
			id := ""
			switch {
			case rt.public || rt.self || rt.op == "streamEvents":
				continue
			case rt.at == atRun:
				id = r.run
			case rt.in == inPath:
				id = r.session
			case rt.in == inTurn:
				id = r.turn
			case rt.in == inWorkspace:
				id = place
			case rt.op == "removeOn":
				id = r.onRow
			case rt.res == policy.Agent && strings.Contains(rt.path, "{id}"):
				id = string(r.agent)
			case rt.res == policy.Automation && strings.Contains(rt.path, "{id}"):
				id = r.autoName
			default:
				continue
			}
			body := ""
			if rt.method != http.MethodGet {
				body = `{}`
			}
			if rt.op == "updateSession" {
				body = `{"title":"mine now"}`
			}
			code, raw := with(t, x.env, bearer, rt.method, pathOf(rt, id), body)
			if rt.level == policy.Read {
				if reads++; code == http.StatusForbidden || strings.Contains(raw, `"error":"no such`) && !strings.Contains(rt.path, "{call}") && !strings.Contains(rt.path, "{message}") {
					t.Errorf("%s reads %s: %d %.200s", who, rt.path, code, raw)
				}
				continue
			}
			if acts++; code != http.StatusForbidden {
				t.Errorf("%s: %s %s (%s): %d %.200s, want 403", who, rt.method, rt.path, rt.op, code, raw)
			}
		}
		for _, c := range []struct{ path, body string }{
			{"/api/v0/turns", `{"session":"` + r.session + `","prompt":"x"}`},
			{"/api/v0/turns", `{"session":"` + r.session + `","agent":"Shared","prompt":"x"}`},
			{"/api/v0/turns", `{"session":"` + r.session + `","command":"ls"}`},
			{"/api/v0/turns", `{"agent":"Shared","prompt":"x","scratch":"own"}`},
			{"/api/v0/sessions", `{"agent":"Mine","workspace":"` + place + `"}`},
			{"/api/v0/events", `{"kind":"x.p.n","session":"` + r.session + `"}`},
			{"/api/v0/ons", `{"event":"turn.completed","filter":{"session":"` + r.session + `"},"session":"` + own.Session + `"}`},
			{"/api/v0/ons", `{"event":"turn.completed","filter":{"session":"` + own.Session + `"},"session":"` + r.session + `"}`},
			{"/api/v0/ons", `{"every":"1h","key":"KEY","turn":{"session":"` + r.session + `","prompt":"x"}}`},
			{"/api/v0/ons", `{"every":"1h","key":"KEY","turn":{"agent":"Shared","prompt":"x"}}`},
		} {
			key := below.ID
			if who != "a key" {
				key = turnJob(t, x.env, own.Turn).Spec.AgentKey
			}
			if who != "a key" && strings.Contains(c.body, `"command"`) {
				continue // a turn's command names no session: it runs in the turn's own
			}
			if code, raw := with(t, x.env, bearer, "POST", c.path, strings.Replace(c.body, "KEY", key, 1)); code != http.StatusForbidden {
				t.Errorf("%s: POST %s %s: %d %.200s, want 403", who, c.path, c.body, code, raw)
			}
		}
	}
	if acts < 14 || reads < 30 {
		t.Errorf("%d acts and %d reads: the table changed under this test", acts, reads)
	}
}

// A name may be used again. What the one that had it before made stays its own key's: the
// run and its events, the on that starts it and why it skipped, and a removed agent.
func TestANameUsedAgainHandsNothingOver(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	a, b := x.alice, x.bob
	// An automation that starts itself, and skips once.
	timed := func(p person) string {
		return "package: timed\nkind: automation\nversion: 1\ntitle: " + p.word + "\ndescription: D.\nneeds: {agents: [" + p.agentName + "]}\non: {schedule: {every: 1h}, call: {}}\nsteps:\n  - id: ask\n    uses: ask_agent\n    with: {agent: " + p.agentName + ", prompt: " + p.word + "}\n"
	}
	x.added(t, a.key.Key, timed(a), nil)
	x.goes(t, time.Hour)
	x.goes(t, time.Hour)
	run := x.runsOf(t, "timed")[0].ID
	on := ""
	for _, o := range x.list(t) {
		if o.Automation == "timed" {
			on = o.ID
		}
	}
	remove := func(path string) {
		t.Helper()
		if code, raw := with(t, x.env, a.key.Key, "DELETE", path, ""); code != http.StatusNoContent {
			t.Fatalf("DELETE %s: %d %s", path, code, raw)
		}
		x.loop(t)
	}
	remove("/api/v0/automations/timed")
	remove("/api/v0/agents/" + string(a.agent))
	x.added(t, b.key.Key, timed(b), nil)
	taken := x.agentBy(t, b.key.Key, a.agentName)
	x.loop(t)
	tellDue(t, x.env)

	path := "/api/v0/automations/runs/" + run
	if code, raw := with(t, x.env, b.key.Key, "GET", path, ""); code != http.StatusNotFound {
		t.Errorf("Bob reads Alice's run: %d %.200s", code, raw)
	}
	if code, raw := with(t, x.env, a.key.Key, "GET", path, ""); code != http.StatusOK {
		t.Errorf("Alice reads her run: %d %.200s", code, raw)
	}
	_, list := with(t, x.env, b.key.Key, "GET", "/api/v0/automations/runs?automation=timed", "")
	if strings.Contains(list, run) {
		t.Errorf("Bob lists Alice's run: %s", list)
	}
	tell := func(p person) string {
		kind := event.Kind("x.end." + p.key.Name)
		if _, _, err := x.store.Append(event.Event{ID: "evt_end_" + p.key.Name, Kind: kind, Session: p.session, Time: x.at}); err != nil {
			t.Fatal(err)
		}
		// A key's events are read by lines, not by who made it, and an agent's key is
		// named by the agent.
		all := strings.Split(streamUntil(t, x.env, p.key.Key, string(kind)), "\n\n")
		return strings.Join(slices.DeleteFunc(all, func(e string) bool { return strings.Contains(e, "event: key.") }), "\n\n")
	}
	bob, alice := tell(b), tell(a)
	for what, w := range map[string]string{"run": run, "on": on, "agent": string(a.agent), "word": a.word} {
		if w == "" {
			t.Fatalf("no %s to look for", what)
		}
		if i := strings.Index(bob, w); i >= 0 {
			t.Errorf("Bob's stream tells of Alice's %s %s: %.300s", what, w, bob[max(0, i-200):])
		}
		if what != "word" && !strings.Contains(alice, w) {
			t.Errorf("Alice's stream lacks her own %s %s", what, w)
		}
	}
	if !strings.Contains(bob, string(taken)) {
		t.Error("Bob's stream lacks his own agent")
	}
}

// A stream stays open while a name goes to another's thing. What is told by a name alone,
// such as what a refusal names, is asked of who has it by then.
func TestAStreamLearnsThatANameIsAnothersToo(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	a, b := x.alice, x.bob
	chain, err := x.q.Chain(queue.DefaultTeam, a.key.ID)
	if err != nil {
		t.Fatal(err)
	}
	c := x.api.callerFor(run.KeyGrant(x.api.grantOwner(), a.key.ID, a.key.Name, chain))
	r := x.api.eventsFor(c, "streamEvents")
	tells := func(on string) bool {
		data, err := json.Marshal(event.Event{Kind: event.ActionRefused, Resource: on, PolicyChain: []string{a.key.ID}})
		if err != nil {
			t.Fatal(err)
		}
		_, ok := r.serves(data)
		return ok
	}
	on := []string{policy.Named(policy.Automation, a.autoName), policy.Named(policy.Agent, a.agentName)}
	for _, on := range on {
		if !tells(on) {
			t.Fatalf("%s is hers alone, and is not told", on)
		}
	}
	for _, path := range []string{"/api/v0/automations/" + a.autoName, "/api/v0/agents/" + string(a.agent)} {
		if code, raw := with(t, x.env, a.key.Key, "DELETE", path, ""); code != http.StatusNoContent {
			t.Fatalf("DELETE %s: %d %s", path, code, raw)
		}
	}
	x.loop(t)
	from := x.store.Last()
	x.added(t, b.key.Key, strings.NewReplacer("gap_scan", a.autoName, "Scout", b.agentName, "Steward", b.agentName).Replace(strings.Replace(gapScan, "[Scout, Steward]", "[Scout]", 1)), nil)
	x.agentBy(t, b.key.Key, a.agentName)
	x.loop(t)
	tellDue(t, x.env)
	recs, err := x.store.After(from, store.Filter{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.know(recs); err != nil {
		t.Fatal(err)
	}
	for _, on := range on {
		if tells(on) {
			t.Errorf("%s is Bob's now, and Alice's stream still tells what was refused on it", on)
		}
	}
}

// The title of the automation a turn is of is told by its run: to who reads that
// automation, and not to who has one of its name now.
func TestATitleIsOfItsRunsAutomation(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	file := func(title, agent string) string {
		return "package: titled\nkind: automation\nversion: 1\ntitle: " + title + "\ndescription: D.\nneeds: {agents: [" + agent + "]}\non: {call: {}}\nsteps:\n  - id: ask\n    uses: ask_agent\n    with: {agent: " + agent + ", prompt: go}\n"
	}
	x.added(t, token, file("wallaby", "Writer"), nil)
	s := x.theTurn(t, x.run(t, token, "titled", `{}`), "ask").Session
	if code, raw := with(t, x.env, token, "DELETE", "/api/v0/automations/titled", ""); code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", code, raw)
	}
	x.loop(t)
	x.added(t, x.bob.key.Key, file("numbat", x.bob.agentName), nil)
	x.lines(t, x.keyID(t), allowing(policy.Rule{Action: "read", On: "Session::" + s}))
	for _, path := range []string{"/api/v0/sessions/" + s, "/api/v0/turns?session=" + s} {
		if _, raw := with(t, x.env, token, "GET", path, ""); !strings.Contains(raw, "wallaby") {
			t.Errorf("the first key reads no title at %s: %.300s", path, raw)
		}
		if code, raw := with(t, x.env, x.bob.key.Key, "GET", path, ""); code != http.StatusOK || !strings.Contains(raw, s) || strings.Contains(raw, "wallaby") {
			t.Errorf("Bob at %s: %d %.300s", path, code, raw)
		}
	}
}

// An on that names no session, such as a timer whose every turn opens one, is its key's.
func TestAnOnOfNoSessionIsItsKeys(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	on := x.made(t, x.alice.key.Key, `{"every":"1h","key":"alice","turn":{"agent":"Painter","prompt":"quokka again"}}`).ID
	tellDue(t, x.env)
	lists := func(bearer string) bool {
		_, raw := with(t, x.env, bearer, "GET", "/api/v0/ons", "")
		return strings.Contains(raw, on)
	}
	if lists(x.bob.key.Key) {
		t.Error("Bob lists Alice's timer")
	}
	if !lists(x.alice.key.Key) || !lists(token) {
		t.Error("Alice or the first key does not list it")
	}
	code, raw := with(t, x.env, x.bob.key.Key, "DELETE", "/api/v0/ons/"+on, "")
	if noCode, none := with(t, x.env, x.bob.key.Key, "DELETE", "/api/v0/ons/on_0000000000000000", ""); code != noCode || raw != none {
		t.Errorf("Bob removes it: %d %s, of none: %d %s", code, raw, noCode, none)
	}
	kind := event.Kind("x.end")
	if _, _, err := x.store.Append(event.Event{ID: "evt_end", Kind: kind, Session: x.bob.session, Time: x.at}); err != nil {
		t.Fatal(err)
	}
	if got := streamUntil(t, x.env, x.bob.key.Key, string(kind)); strings.Contains(got, on) {
		t.Error("Bob's stream tells of it")
	}
}

// A session as 0.8.0 wrote it names the keys it belongs to, sorted, and not which opened
// it. The record says that by its origin: the turn that asked, the run whose step did, or
// the timer. That key's lines share it, and no other's.
func TestASessionFromBeforeItsOpenerWasRecorded(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	x.agentBy(t, token, "Opener")
	first := x.turnBy(t, token, `{"agent":"Opener","prompt":"prepare"}`)
	key := turnJob(t, x.env, first.Turn).Spec.AgentKey
	asked := x.turnBy(t, "tok_"+first.Turn, `{"agent":"Opener","prompt":"check","scratch":"asker"}`).Session
	// A run its agent's turn starts, of the first key's automation.
	x.lines(t, x.keyID(t), allowing(policy.Rule{Action: "startTurn", On: "Agent::**"}, policy.Rule{Action: "read", On: "Agent::**"}, policy.Rule{Action: "runAutomation", On: "Automation::**"}))
	x.added(t, token, gapScan, nil)
	run := x.run(t, "tok_"+x.turnBy(t, token, `{"agent":"Opener","prompt":"again"}`).Turn, "gap_scan", `{}`)
	step := x.theTurn(t, run, "scan").Session
	x.lines(t, x.keyID(t), policy.Root())
	reader := keyWith(t, x.env, "tok_"+first.Turn, "reader", "")
	events, err := x.store.WholeEvents(event.SessionCreated, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	older := func(session, id string, change func(*event.Event)) {
		t.Helper()
		for _, e := range events {
			if e.Session != session {
				continue
			}
			if e.KeyID != key || len(e.Owners) < 2 || e.Origin == nil {
				t.Fatalf("%s: opened by %s, of %v, from %+v", session, e.KeyID, e.Owners, e.Origin)
			}
			e.ID, e.Session, e.Workspace, e.KeyID, e.IdempotencyKey, e.RequestHash = "sc_"+id, id, id, "", "", ""
			o := *e.Origin
			e.Origin = &o
			change(&e)
			if _, _, err := x.store.Append(e); err != nil {
				t.Fatal(err)
			}
			return
		}
		t.Fatalf("no session.created of %s", session)
	}
	as := func(*event.Event) {}
	older(asked, "aaaaaaaaaaaaaaaa", as)
	older(asked, "bbbbbbbbbbbbbbbb", func(e *event.Event) { e.Origin.Session, e.Origin.MadeIn = "", e.Origin.Session }) // report none
	older(step, "cccccccccccccccc", as)
	older(asked, "dddddddddddddddd", func(e *event.Event) { e.Origin.Turn = "t_0000000000000000" }) // of a turn the queue does not hold
	// Of a timer; and of one whose key is none of the session's, which opened nothing here.
	every := func(bearer, key, agent string) string {
		return x.made(t, bearer, `{"every":"1h","key":"`+key+`","turn":{"agent":"`+agent+`","prompt":"x"}}`).ID
	}
	timers := map[string]string{"eeeeeeeeeeeeeeee": every("tok_"+first.Turn, key, "Opener"), "ffffffffffffffff": every(x.alice.key.Key, x.alice.key.ID, x.alice.agentName)}
	for id, on := range timers {
		older(asked, id, func(e *event.Event) { e.Origin = &event.Origin{Kind: event.OriginOn, On: on} })
	}
	x.lines(t, x.alice.key.ID, allowing(policy.Rule{Action: "read", On: "Session::*"}))
	if below := keyWith(t, x.env, x.alice.key.Key, "below", ""); true {
		if code, raw := with(t, x.env, below.Key, "GET", "/api/v0/sessions/ffffffffffffffff", ""); code != http.StatusNotFound {
			t.Errorf("shared by a key it does not belong to: %d %.200s", code, raw)
		}
	}
	reads := func(bearer, id string) bool {
		t.Helper()
		code, _ := with(t, x.env, bearer, "GET", "/api/v0/sessions/"+id, "")
		_, list := with(t, x.env, bearer, "GET", "/api/v0/sessions", "")
		if (code == http.StatusOK) != strings.Contains(list, `"id":"`+id+`"`) {
			t.Errorf("%s: alone %d, and the list says otherwise", id, code)
		}
		return code == http.StatusOK
	}
	ids := map[string]bool{"aaaaaaaaaaaaaaaa": true, "bbbbbbbbbbbbbbbb": true, "cccccccccccccccc": true, "dddddddddddddddd": false, "eeeeeeeeeeeeeeee": true, "ffffffffffffffff": false}
	for id := range ids {
		if reads(reader.Key, id) {
			t.Errorf("%s is read before a line shares it", id)
		}
		if !reads("tok_"+first.Turn, id) || !reads(token, id) {
			t.Errorf("%s is not its own keys' to read", id)
		}
	}
	read := policy.Rule{Action: "read", On: "Session::*"}
	x.lines(t, x.keyID(t), allowing(read))
	for id := range ids {
		if reads(reader.Key, id) {
			t.Errorf("%s is shared by a key that did not open it", id)
		}
	}
	x.lines(t, key, allowing(read))
	for id, want := range ids {
		if got := reads(reader.Key, id); got != want {
			t.Errorf("%s, shared by its opener: read %v, want %v", id, got, want)
		}
	}
}

// An on asks with its key each time it delivers: once the session it goes to is shared
// for reading alone, nothing more is sent there.
func TestAnOnLosesASessionSharedOnlyToRead(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	x.delivers()
	agent := policy.Rule{Action: "startTurn", On: "Agent::Writer"}
	s := x.turnBy(t, token, `{"agent":"Writer","prompt":"hi"}`)
	x.finish(t, turnJob(t, x.env, s.Turn), "ready", "")
	x.lines(t, x.keyID(t), allowing(agent, policy.Rule{Action: "write", On: "Session::*"}))
	if code, _, raw := x.register(t, x.bob.key.Key, `{"event":"turn.completed","filter":{"session":"`+x.bob.session+`"},"session":"`+s.Session+`","report":"every"}`); code != http.StatusCreated {
		t.Fatalf("on: %d %s", code, raw)
	}
	n := func() (n int) {
		for _, j := range x.jobs(t) {
			if j.Session == s.Session {
				n++
			}
		}
		return n
	}
	x.finish(t, turnJob(t, x.env, x.bob.turn), "first", "")
	x.loop(t)
	if got := n(); got != 2 {
		t.Fatalf("while it may write there: %d turns, want 2", got)
	}
	x.lines(t, x.keyID(t), allowing(agent, policy.Rule{Action: "read", On: "Session::*"}))
	more := x.turnBy(t, x.bob.key.Key, `{"session":"`+x.bob.session+`","prompt":"more"}`)
	x.finish(t, turnJob(t, x.env, more.Turn), "second", "")
	x.loop(t)
	if got := n(); got != 2 {
		t.Errorf("once it may only read: %d turns, want 2", got)
	}
}
