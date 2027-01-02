package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
)

// fieldsWith are the fields of the JSON value v that hold word, by their path, with no index.
func fieldsWith(v any, word, at string) (out []string) {
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			out = append(out, fieldsWith(x, word, at+"."+k)...)
		}
	case []any:
		for _, x := range v {
			out = append(out, fieldsWith(x, word, at)...)
		}
	case string:
		if strings.Contains(v, word) {
			out = append(out, at)
		}
	}
	return out
}

// Alice's Painter does work by itself: Alice's other agent Easel does not see it. Its result
// is delivered into a session Alice opened, and it asks for a turn there, adds a word to one
// and opens a session beside it, all of which Easel reads. Every read of the table and the
// stream is walked: no field of them names that work, and the kind of origin is still told.
// Painter's own turn in that session, and Alice's key, are told all.
func TestNoRowNamesTheHiddenWorkItCameFrom(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	place := x.painter.Session // Alice's, of Painter
	hid := x.turnBy(t, "tok_"+x.painter.Turn, `{"agent":"Easel","prompt":"dig","scratch":"own","on":"`+x.fr.Machine()+`"}`)
	hidden := x.agentBy(t, "tok_"+x.painter.Turn, "Digger")
	ws := x.workspaceOf(t, place)
	from := event.Origin{Kind: event.OriginResult, Session: hid.Session, Turn: hid.Turn, TurnKind: "turn", Agent: string(hidden), ReplyTo: hid.Message}
	asked := event.Origin{Kind: event.OriginAsked, Session: hid.Session, Turn: hid.Turn}
	step := event.StepOrigin(x.easels.autoName, x.easels.run, "scan", hid.Session, hid.Turn)
	begins := func(turn, session string, o *event.Origin) []event.Event {
		return []event.Event{{ID: "ts_" + turn, Kind: event.TurnStarted, Session: session, Turn: turn, Time: x.at, Workspace: ws, AgentID: x.alice.agent, Origin: o,
			IdempotencyKey: "result/on_1/" + o.Session + "/" + o.Run + "/" + session}}
	}
	opens := func(session string, o *event.Origin) event.Event {
		return event.Event{ID: "sc_" + session, Kind: event.SessionCreated, Session: session, Workspace: ws, Time: x.at, Origin: o, Owners: []string{x.alice.key.ID}, KeyID: x.alice.key.ID}
	}
	const beside, apart = "00000000000000b1", "00000000000000b2"
	evs := append(begins("t_result", place, &from), begins("t_asked", place, &asked)...)
	evs = append(evs, begins("t_step", place, step)...)
	evs = append(evs, opens(beside, &asked), opens(apart, &event.Origin{Kind: event.OriginAsked, MadeIn: hid.Session, Turn: hid.Turn}),
		event.Event{ID: "ca_1", Kind: event.ContextAdded, Session: place, Turn: "t_asked", Time: x.at, Added: []event.Added{{Kind: event.AddedNote, Text: "a word", From: &event.By{Kind: event.ByAgent, Session: hid.Session, Turn: hid.Turn, Agent: hidden}}}},
		event.Event{ID: "te_1", Kind: event.TurnEnded, Turn: "t_result", JobSession: place, Time: x.at, Origin: &from},
		event.Event{ID: "wc_1", Kind: event.WorkspaceCreated, Workspace: ws, Time: x.at, Origin: &asked})
	for _, e := range evs {
		if _, _, err := x.store.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	tellDue(t, x.env)
	words := map[string]string{"its session": hid.Session, "its turn": hid.Turn, "its agent": string(hidden), "its message": string(hid.Message), "the run": x.easels.run, "the automation": x.easels.autoName}
	// Painter's Sketch does not see the run that Easel made; Easel does.
	told := func(who, bearer, own, end string, read func(name string, kinds map[string]bool, at map[string][]string)) {
		t.Helper()
		if _, _, err := x.store.Append(event.Event{ID: end, Kind: event.Kind(end), Session: own, Time: x.at}); err != nil {
			t.Fatal(err)
		}
		note := func(what, raw string, at map[string][]string, kinds map[string]bool) {
			var v any
			if json.Unmarshal([]byte(raw), &v) != nil {
				return
			}
			for name, w := range words {
				for _, f := range fieldsWith(v, w, what+": ") {
					if !slices.Contains(at[name], f) {
						at[name] = append(at[name], f)
					}
				}
			}
			for _, k := range []string{event.OriginResult, event.OriginAsked, event.OriginAutomation} {
				if slices.ContainsFunc(fieldsWith(v, k, ""), func(f string) bool { return strings.HasSuffix(f, ".origin.kind") }) {
					kinds[k] = true
				}
			}
		}
		at, kinds := map[string][]string{}, map[string]bool{}
		routesRead := 0
		for _, rt := range routes {
			if rt.method != http.MethodGet || rt.public || rt.self || rt.op == "streamEvents" || rt.op == "turnProcesses" {
				continue // a stream is read below, and the processes of a turn wait for its runner
			}
			for _, p := range []person{{session: place, turn: "t_result"}, {session: beside, turn: "t_asked"}, {session: apart, turn: "t_step"}} {
				p.workspace, p.agent, p.autoName, p.run, p.key = ws, x.alice.agent, x.alice.autoName, x.alice.run, x.alice.key
				id, _ := thingOf(rt, p)
				code, raw := with(t, x.env, bearer, "GET", pathOf(rt, firstNonEmpty(id, "x")), "")
				if note(rt.op, raw, at, kinds); code == http.StatusOK {
					routesRead++
				}
			}
		}
		if routesRead < 40 {
			t.Errorf("%s: %d reads answered", who, routesRead)
		}
		read("the routes", kinds, at)
		at, kinds = map[string][]string{}, map[string]bool{}
		for _, line := range strings.Split(streamUntil(t, x.env, bearer, end), "\n") {
			if d, ok := strings.CutPrefix(line, "data: "); ok {
				var k struct{ Kind string }
				if err := json.Unmarshal([]byte(d), &k); err != nil {
					t.Fatal(err)
				}
				note(k.Kind, d, at, kinds)
			}
		}
		read("the stream", kinds, at)
	}
	told("Easel", "tok_"+x.easel.Turn, x.easel.Session, "x.end.easel", func(where string, kinds map[string]bool, at map[string][]string) {
		if !kinds[event.OriginResult] || !kinds[event.OriginAsked] || !kinds[event.OriginAutomation] {
			t.Errorf("Easel, %s: the kinds of origin told are %v", where, kinds)
		}
		for name, fields := range at {
			if name != "the run" && name != "the automation" { // Easel's own
				t.Errorf("Easel, %s: %s is named by %v", where, name, fields)
			}
		}
	})
	told("alice", x.alice.key.Key, x.alice.session, "x.end.alice", func(where string, _ map[string]bool, at map[string][]string) {
		for name := range words {
			if len(at[name]) == 0 {
				t.Errorf("Alice's own key, %s: %s is not told", where, name)
			}
		}
	})
	// What only Painter's turn reads in its own session, it was told as it was asked.
	origin := func(bearer, turn string) event.Origin {
		t.Helper()
		var o OneTurn
		code, raw := with(t, x.env, bearer, "GET", "/api/v0/turns/"+turn+"?session="+place, "")
		if code != http.StatusOK || json.Unmarshal([]byte(raw), &o) != nil || o.Turn.Origin == nil {
			t.Fatalf("%s: %d %s", turn, code, raw)
		}
		return *o.Turn.Origin
	}
	if o := origin("tok_"+x.painter.Turn, "t_asked"); o != asked {
		t.Errorf("its own session's: %+v", o)
	}
	if o := origin("tok_"+x.painter.Turn, "t_result"); o != from {
		t.Errorf("the result of its own work: %+v", o)
	}
	// The run is Easel's: a key that is given Alice's own session alone sees neither.
	bob := x.keyOf(t, x.alice.key.Key, "low", policy.Rule{Action: "read"})
	lines := policy.Spec{Allow: append(policy.Root().Allow, policy.Rule{Action: "read", On: "Session::" + place})}
	x.lines(t, x.alice.key.ID, lines)
	if o := origin(bob.Key, "t_step"); o != (event.Origin{Kind: event.OriginAutomation}) {
		t.Errorf("a step of a run that is not seen: %+v", o)
	}
}

// A run is of who started it. One that Easel started of an automation Alice made, which her
// other agent Painter sees, is not Painter's to see: no origin names it, nor its automation,
// its step or its title. Easel and Alice are told all.
func TestAnOriginNamesNoHiddenRunOfASeenAutomation(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	run := x.run(t, "tok_"+x.easel.Turn, x.alice.autoName, `{}`)
	place := x.painter.Session // Alice's, which each of them reads
	from := *event.StepOrigin(x.alice.autoName, run, "scan", "", "")
	if _, _, err := x.store.Append(event.Event{ID: "ts_r", Kind: event.TurnStarted, Session: place, Turn: "t_r", Time: x.at, AgentID: x.alice.agent, Origin: &from}); err != nil {
		t.Fatal(err)
	}
	tellDue(t, x.env)
	if code, raw := with(t, x.env, "tok_"+x.rook.Turn, "GET", "/api/v0/automations/"+x.alice.autoName, ""); code != http.StatusNotFound {
		t.Fatalf("another's agent: %d %s", code, raw)
	}
	other := x.turnBy(t, x.alice.key.Key, `{"agent":"Painter","prompt":"look"}`) // of Painter, in another session
	for _, c := range []struct {
		who, bearer string
		sees        bool
	}{{"Painter", "tok_" + other.Turn, false}, {"Easel", "tok_" + x.easel.Turn, true}, {"Alice", x.alice.key.Key, true}} {
		if code, raw := with(t, x.env, c.bearer, "GET", "/api/v0/automations/"+x.alice.autoName, ""); code != http.StatusOK {
			t.Errorf("%s sees the automation: %d %s", c.who, code, raw)
		}
		want := http.StatusNotFound
		if c.sees {
			want = http.StatusOK
		}
		if code, raw := with(t, x.env, c.bearer, "GET", "/api/v0/automations/runs/"+run, ""); code != want {
			t.Errorf("%s, of the run: %d %s", c.who, code, raw)
		}
		var one OneTurn
		_, raw := with(t, x.env, c.bearer, "GET", "/api/v0/turns/t_r?session="+place, "")
		if json.Unmarshal([]byte(raw), &one) != nil || one.Turn.Origin == nil {
			t.Fatalf("%s: %s", c.who, raw)
		}
		o := *one.Turn.Origin
		if c.sees && (o.Run != run || o.Automation != x.alice.autoName || o.Step != "scan" || o.Title == "") || !c.sees && o != (event.Origin{Kind: event.OriginAutomation}) {
			t.Errorf("%s is told %+v", c.who, o)
		}
		if _, raw := with(t, x.env, c.bearer, "GET", "/api/v0/sessions/"+place+"/events?limit=1000", ""); strings.Contains(raw, run) != c.sees {
			t.Errorf("%s, in the events: %v", c.who, !c.sees)
		}
	}
}
