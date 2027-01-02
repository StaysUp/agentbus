package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// The sessions an agent's turn may start a turn in are one rule, whatever starts it.

// Every way to start a turn in a session, asked by a turn of Easel, in a folder: by the
// turn itself, by a timer, by a delivery, and by a step of a run it starts. Into its own
// and one it opened, each may. Into its maker's, which it reads, none may, and each says
// so in the same words. Of a session it does not see each answers as of none.
func TestEveryWayToSendIsOneRule(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	easel := "tok_" + x.easel.Turn
	key := turnJob(t, x.env, x.easel.Turn).Spec.AgentKey
	opened := x.turnBy(t, easel, `{"agent":"Painter","prompt":"mine"`+x.place(easel)+`}`).Session
	x.added(t, easel, "package: ask_there\nkind: automation\nversion: 1\ntitle: T\ndescription: D.\ninputs: {type: object, required: [to], properties: {to: {type: string}}}\non: {call: {}}\nsteps:\n  - id: send\n    uses: call_api\n    with: {method: POST, path: /api/v0/turns, body: {session: \"{inputs.to}\", prompt: hi}}\n", nil)
	x.added(t, easel, "package: hear_there\nkind: automation\nversion: 1\ntitle: T\ndescription: D.\ninputs: {type: object, required: [to], properties: {to: {type: string}}}\non: {call: {}}\nsteps:\n  - id: send\n    uses: call_api\n    with: {method: POST, path: /api/v0/ons, body: {event: turn.completed, filter: {session: "+x.painter.Session+"}, session: \"{inputs.to}\"}}\n", nil)
	post := func(path, body string) func(to string) (int, string) {
		return func(to string) (int, string) {
			return with(t, x.env, easel, "POST", path, strings.ReplaceAll(body, "TO", to))
		}
	}
	step := func(name string) func(to string) (int, string) {
		return func(to string) (int, string) {
			run := x.run(t, easel, name, `{"inputs":{"to":"`+to+`"}}`)
			x.loop(t)
			_, raw := with(t, x.env, easel, "GET", "/api/v0/automations/runs/"+run, "")
			if strings.Contains(raw, `"error"`) {
				return http.StatusForbidden, raw
			}
			return http.StatusCreated, raw
		}
	}
	const none = "0000000000000000"
	for what, send := range map[string]func(string) (int, string){
		"a turn":                    post("/api/v0/turns", `{"session":"TO","prompt":"hi"}`),
		"a timer":                   post("/api/v0/ons", `{"every":"1h","key":"`+key+`","turn":{"session":"TO","agent":"Painter","prompt":"hi"}}`),
		"a delivery":                post("/api/v0/ons", `{"event":"turn.completed","filter":{"session":"`+x.painter.Session+`"},"session":"TO"}`),
		"a turn a step asks":        step("ask_there"),
		"a delivery a step asks of": step("hear_there"),
	} {
		if code, raw := send(opened); code/100 != 2 {
			t.Errorf("%s, into one it opened: %d %.400s", what, code, raw)
		}
		if code, raw := send(x.alice.session); code != http.StatusForbidden || !strings.Contains(raw, "belongs to other keys") {
			t.Errorf("%s, into its maker's: %d %.400s", what, code, raw)
		}
		if strings.Contains(what, "step") {
			continue // its run has an id of its own
		}
		code, raw := send(x.bob.session)
		if noCode, noRaw := send(none); code/100 != 4 || code != noCode || strings.ReplaceAll(raw, x.bob.session, none) != noRaw {
			t.Errorf("%s, into another's: %d %.300s, into none: %d %.300s", what, code, raw, noCode, noRaw)
		}
	}
}

// A delivery is asked again each time. One made before the rule held, into a session of
// its maker's key, starts nothing there and says why; one into the turn's own session goes
// on; and the person's own on, by their key, still delivers into their session.
func TestADeliveryIsAskedAsATurnEachTime(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	x.delivers()
	var refused []string
	x.q.ReportRefusedWith(func(on, session string, _ queue.Job, why string) { refused = append(refused, on+" "+session+" "+why) })
	turns := func(session string) (n int) {
		for _, j := range x.jobs(t) {
			if j.Session == session {
				n++
			}
		}
		return n
	}
	maker := queue.MakerOf(queue.Cause{}, x.easel.Session, x.easel.Turn, "")
	old, err := x.q.RegisterWatchOn(queue.DefaultTeam, queue.OnTurnCompleted, queue.OnFilter{Session: x.painter.Session}, x.alice.session, queue.OnReportEvery, "", maker, x.store.Last())
	if err != nil {
		t.Fatal(err)
	}
	if code, _, raw := x.register(t, "tok_"+x.easel.Turn, `{"event":"turn.completed","filter":{"session":"`+x.painter.Session+`"},"report":"every"}`); code != http.StatusCreated {
		t.Fatalf("into its own: %d %s", code, raw)
	}
	hers, own := turns(x.alice.session), turns(x.easel.Session)
	x.finish(t, turnJob(t, x.env, x.painter.Turn), "a word", "")
	x.loop(t)
	if turns(x.alice.session) != hers || turns(x.easel.Session) != own+1 {
		t.Errorf("turns in the maker's session: %d, were %d; in its own: %d, were %d", turns(x.alice.session), hers, turns(x.easel.Session), own)
	}
	if len(refused) != 1 || !strings.HasPrefix(refused[0], old.ID+" "+x.alice.session+" this session belongs to other keys") {
		t.Errorf("the refused deliveries, as the record is told: %q", refused)
	}
	if code, _, raw := x.register(t, x.alice.key.Key, `{"event":"turn.completed","filter":{"session":"`+x.easel.Session+`"},"session":"`+x.alice.session+`","report":"every"}`); code != http.StatusCreated {
		t.Fatalf("by her key: %d %s", code, raw)
	}
	x.finish(t, turnJob(t, x.env, x.easel.Turn), "done", "")
	x.loop(t)
	if turns(x.alice.session) != hers+1 {
		t.Errorf("her own on: %d turns in her session, want %d", turns(x.alice.session), hers+1)
	}
}
