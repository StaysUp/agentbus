package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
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
// A stream stays open while a name goes to another's thing. What is told by a name alone,
// The title of the automation a turn is of is told by its run: to who reads that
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
