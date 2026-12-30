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
// In a session of its own a key's turns are decided by its agent alone, as before 0.8.1: a
// key whose lines name only agents sends there, and a line on startTurn that names a
// Every act of the table, on a thing shared to read: each is refused, with 403, as the
// thing is there. A route added to the table is asked too, and so is each body that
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
