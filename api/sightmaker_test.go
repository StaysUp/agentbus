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

// An agent sees what the key that made it made itself, beside its own.

// makerEnv is two people and the root, with what each made, and what Alice's second agent
// made by itself.
type makerEnv struct {
	*sightEnv
	root, easels person
	// A turn of each agent, each in a folder of its own, and asked by who made the agent.
	rook, painter, easel, sketch, mason, trowel Started
	easelID                                     string
}

func newMakerEnv(t *testing.T) *makerEnv {
	t.Helper()
	x := &makerEnv{sightEnv: newSightEnv(t)}
	x.root = x.madeBy(t, token, "root", "Rook", "ocelot")
	x.root.key.ID = x.keyID(t)
	x.easelID = string(x.agentBy(t, x.alice.key.Key, "Easel"))
	x.agentBy(t, x.bob.key.Key, "Trowel")
	a, b := x.alice.key.Key, x.bob.key.Key
	x.rook, x.painter, x.easel = x.turnIn(t, token, "Rook"), x.turnIn(t, a, "Painter"), x.turnIn(t, a, "Easel")
	x.mason, x.trowel = x.turnIn(t, b, "Mason"), x.turnIn(t, b, "Trowel")
	x.easels = x.madeBy(t, "tok_"+x.easel.Turn, "easel", "Sketch", "narwhal")
	x.easels.key = keyWith(t, x.env, "tok_"+x.easel.Turn, "easels own", "")
	x.sketch = x.turnIn(t, "tok_"+x.easel.Turn, "Sketch")
	return x
}

func (x *makerEnv) turnIn(t *testing.T, bearer, agent string) Started {
	t.Helper()
	ref, _ := x.folderRef(t, t.TempDir())
	return x.turnBy(t, bearer, `{"agent":"`+agent+`","folder_ref":"`+ref+`","prompt":"hi"}`)
}

// Who sees whose things, one of each kind: in a list, by itself, in the stream, to ask, to
// send to and to stop. What is not seen is answered as what is not there.
func TestAnAgentSeesWhatItsMakerMade(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	things := []struct {
		of    string
		p     person
		maker string // makes one more turn like p's
	}{{"the root", x.root, token}, {"alice", x.alice, x.alice.key.Key}, {"easel", x.easels, "tok_" + x.easel.Turn}, {"bob", x.bob, x.bob.key.Key}}
	actors := []struct{ who, bearer, sees, own string }{
		{"alice", x.alice.key.Key, "alice easel", x.alice.session},
		{"bob", x.bob.key.Key, "bob", x.bob.session},
		{"alice's Painter", "tok_" + x.painter.Turn, "alice", x.painter.Session},
		{"alice's Easel", "tok_" + x.easel.Turn, "alice easel", x.easel.Session},
		{"Easel's Sketch", "tok_" + x.sketch.Turn, "easel", x.sketch.Session},
		{"bob's Mason", "tok_" + x.mason.Turn, "bob", x.mason.Session},
		{"bob's Trowel", "tok_" + x.trowel.Turn, "bob", x.trowel.Session},
		{"the root's Rook", "tok_" + x.rook.Turn, "the root", x.rook.Session},
	}
	end := func(who string) string {
		return "x.end." + strings.ToLower(strings.NewReplacer("'", "", " ", "").Replace(who))
	}
	for _, a := range actors { // the last event of each one's stream, in a session of its own
		if _, _, err := x.store.Append(event.Event{ID: "end_" + a.who, Kind: event.Kind(end(a.who)), Session: a.own, Time: x.at}); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range actors {
		get := func(path string) string {
			_, raw := with(t, x.env, a.bearer, "GET", path, "")
			return raw
		}
		agents, sessions, autos := get("/api/v0/agents"), get("/api/v0/sessions?limit=100"), get("/api/v0/automations")
		stream := streamUntil(t, x.env, a.bearer, end(a.who))
		for _, c := range things {
			sees, p := strings.Contains(a.sees, c.of), c.p
			for what, got := range map[string]bool{
				"the agents":      strings.Contains(agents, `"id":"`+string(p.agent)+`"`),
				"the sessions":    strings.Contains(sessions, `"id":"`+p.session+`"`),
				"the automations": strings.Contains(autos, `"name":"`+p.autoName+`"`),
				"the stream":      strings.Contains(stream, p.session) && strings.Contains(stream, p.run),
			} {
				if got != sees {
					t.Errorf("%s: %s hold %s's: %v", a.who, what, c.of, got)
				}
			}
			if !sees && (strings.Contains(stream, p.session) || strings.Contains(stream, p.run)) {
				t.Errorf("%s: the stream tells of %s's", a.who, c.of)
			}
			more := x.turnBy(t, c.maker, `{"agent":"`+p.agentName+`","prompt":"more"`+x.place(c.maker)+`}`)
			want := func(act, method, path, body string, seen, unseen int) {
				t.Helper()
				if !sees {
					seen = unseen
				}
				if code, raw := with(t, x.env, a.bearer, method, path, body); code != seen {
					t.Errorf("%s: %s of %s's: %d %.300s, want %d", a.who, act, c.of, code, raw, seen)
				}
			}
			for _, path := range []string{"/api/v0/agents/" + string(p.agent), "/api/v0/sessions/" + p.session, "/api/v0/turns/" + p.turn + "/record", "/api/v0/automations/" + p.autoName, "/api/v0/automations/runs/" + p.run} {
				want("read "+path, "GET", path, "", http.StatusOK, http.StatusNotFound)
			}
			want("ask", "POST", "/api/v0/turns", `{"agent":"`+p.agentName+`","prompt":"look"`+x.place(a.bearer)+`}`, http.StatusAccepted, http.StatusBadRequest)
			send := `{"session":"` + more.Session + `","prompt":"and"}`
			if !strings.HasPrefix(a.bearer, "tok_") || c.maker == a.bearer {
				want("send", "POST", "/api/v0/turns", send, http.StatusAccepted, http.StatusNotFound)
			} else {
				// A turn sends into no session but its own agent's, as before 0.8.0: it asks
				// the agent instead. It is told why of one it sees alone.
				_, raw := with(t, x.env, a.bearer, "POST", "/api/v0/turns", send)
				if _, none := with(t, x.env, a.bearer, "POST", "/api/v0/turns", `{"session":"0000000000000000","prompt":"and"}`); (raw == none) == sees || sees && !strings.Contains(raw, "belongs to other keys") {
					t.Errorf("%s: send to %s's: %s, of none: %s", a.who, c.of, raw, none)
				}
			}
			want("stop", "POST", "/api/v0/turns/"+more.Turn+"/stop", "", http.StatusAccepted, http.StatusNotFound)
		}
	}
	// Each sees the other agent of its maker, and an agent it made does not see it.
	for bearer, want := range map[string]int{"tok_" + x.painter.Turn: http.StatusOK, "tok_" + x.sketch.Turn: http.StatusNotFound, "tok_" + x.mason.Turn: http.StatusNotFound} {
		if code, raw := with(t, x.env, bearer, "GET", "/api/v0/agents/"+x.easelID, ""); code != want {
			t.Errorf("Easel, read by %s: %d %.200s, want %d", bearer, code, raw, want)
		}
	}
}

// Every route of the table, asked by Alice's second agent: of what Alice made it is told,
// and an act on it is never answered as one on what is not there.
func TestEveryRouteTellsAnAgentOfItsMakersThings(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	reads, acts := 0, 0
	of := x.alice
	of.workspace = x.workspaceOf(t, x.painter.Session) // a scratch is no workspace to read
	of.key = keyWith(t, x.env, x.alice.key.Key, "alices ci", "")
	for _, read := range []bool{true, false} { // the acts change what is read
		for _, rt := range routes {
			id, _ := thingOf(rt, of)
			if rt.public || rt.self || rt.op == "streamEvents" || id == "" || (rt.level == policy.Read) != read {
				continue
			}
			code, raw := with(t, x.env, "tok_"+x.easel.Turn, rt.method, pathOf(rt, id), bodyFor(rt))
			if read {
				reads++
			} else {
				acts++
			}
			if part := strings.Contains(rt.path, "{call}") || strings.Contains(rt.path, "{message}") || strings.Contains(rt.path, "{signin}") || strings.Contains(rt.path, "/files/{path}"); code == http.StatusNotFound && !part {
				t.Errorf("%s %s (%s): %d %.200s", rt.method, rt.path, rt.op, code, raw)
			}
		}
	}
	if reads < 15 || acts < 7 {
		t.Errorf("%d reads, %d acts: the table changed under this test", reads, acts)
	}
}

// A person's key runs a turn on one agent and asks another to review it, as the launch
// check does: the reviewer reads that turn and its record.
func TestAReviewerReadsTheTurnItsPersonNames(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	for name, bearer := range map[string]string{"the first key": token, "a person's": x.alice.key.Key} {
		x.agentBy(t, bearer, "Author "+name[:3])
		x.agentBy(t, bearer, "Reviewer "+name[:3])
		wrote := x.turnBy(t, bearer, `{"agent":"Author `+name[:3]+`","prompt":"write"}`)
		review := x.turnBy(t, bearer, `{"agent":"Reviewer `+name[:3]+`","prompt":"review `+wrote.Turn+`"}`)
		for _, path := range []string{"", "/record", "/tools"} {
			if code, raw := with(t, x.env, "tok_"+review.Turn, "GET", "/api/v0/turns/"+wrote.Turn+path, ""); code != http.StatusOK {
				t.Errorf("%s: GET the turn%s: %d %s", name, path, code, raw)
			}
		}
	}
}

// Its own lines decide what an agent does with its maker's things, and one that names such
// a thing holds, for a turn in its session too.
func TestAnAgentsLinesDecideOnItsMakersThings(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	c := x.callerWith(t, "tok_"+x.easel.Turn)
	s, own := c.session(x.alice.session), c.session(x.easels.session)
	if !c.sees(s) || !c.sees(own) || !c.decideInSession(question{do: "startTurn", of: s}).Allow {
		t.Fatal("it does not see what its maker made, or what it did")
	}
	forbids := policy.Spec{Forbid: []policy.Rule{{Action: "startTurn", On: "Session::**"}, {Action: "read", On: "Agent::Painter"}}}
	c.Chain[len(c.Chain)-1].Spec = &forbids
	if d := c.decideInSession(question{do: "startTurn", of: s}); d.Allow || d.Hidden {
		t.Errorf("a turn in its maker's session, forbidden: %+v", d)
	}
	if d := c.decideInSession(question{do: "startTurn", of: own}); !d.Allow {
		t.Errorf("a turn in its own: %+v", d)
	}
	if d := c.Decide(question{do: "getAgent", of: c.agent(x.alice.agent)}); d.Allow || d.Hidden {
		t.Errorf("its maker's agent, forbidden: %+v", d)
	}
}

// A run is of who started it. One that Bob's agent starts of an automation Alice shares is
// Alice's to read, as it is hers, and not her agents'. One that one of her agents starts
// is not the other's.
func TestARunOfASharedAutomationIsNotItsMakersAgents(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	x.added(t, token, strings.NewReplacer("gap_scan", "team_scan").Replace(gapScan), nil)
	names := []string{"Scout", "Steward"}
	lines := []policy.Rule{{Action: "read", On: "Automation::team_scan"}, {Action: "runAutomation", On: "Automation::team_scan"}}
	for _, n := range names {
		lines = append(lines, policy.Rule{Action: "startTurn", On: "Agent::" + n})
	}
	x.lines(t, x.keyID(t), allowing(lines...))
	bobs := x.run(t, x.bob.key.Key, "team_scan", `{}`)
	roots := x.run(t, token, "team_scan", `{}`)
	easels := x.run(t, "tok_"+x.easel.Turn, x.alice.autoName, `{}`)
	for _, c := range []struct {
		who, bearer, run string
		want             int
	}{
		{"the root's agent, of Bob's", "tok_" + x.rook.Turn, bobs, http.StatusNotFound},
		{"the root's agent, of the root's", "tok_" + x.rook.Turn, roots, http.StatusOK},
		{"Bob, of his", x.bob.key.Key, bobs, http.StatusOK},
		{"Alice, of her agent's", x.alice.key.Key, easels, http.StatusOK},
		{"her other agent", "tok_" + x.painter.Turn, easels, http.StatusNotFound},
	} {
		if code, raw := with(t, x.env, c.bearer, "GET", "/api/v0/automations/runs/"+c.run, ""); code != c.want {
			t.Errorf("%s: %d %.200s, want %d", c.who, code, raw, c.want)
		}
	}
}

// The maker's key ends, and its agents' with it. A turn that still finishes sees what it
// saw, as who made a thing does not change, and no other starts.
func TestAnAgentWhoseMakerEnded(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	c := x.callerWith(t, "tok_"+x.easel.Turn)
	if code, raw := with(t, x.env, token, "DELETE", "/api/v0/keys/"+x.alice.key.ID, ""); code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", code, raw)
	}
	c.sight = x.api.newSight()
	if !c.sees(c.session(x.alice.session)) || !c.sees(c.agent(x.alice.agent)) || c.sees(c.session(x.bob.session)) {
		t.Error("what it sees changed with the end of its maker")
	}
	if code, raw := with(t, x.env, token, "POST", "/api/v0/turns", `{"agent":"`+x.easelID+`","prompt":"hi"}`); code/100 != 4 {
		t.Errorf("a new turn of it: %d %s", code, raw)
	}
}

// A timer that names no session, whose every turn opens one, is seen by the agents of its
// key as any thing that key made, in the list and in the stream. It
// is not theirs to remove. An agent of another, and one a step further, is not told of it.
func TestAnAgentSeesItsMakersTimersOfNoSession(t *testing.T) {
	t.Parallel()
	x := newMakerEnv(t)
	timer := func(bearer, agent string) string {
		var me KeyView
		if _, raw := with(t, x.env, bearer, "GET", "/api/v0/keys/me", ""); json.Unmarshal([]byte(raw), &me) != nil {
			t.Fatal(raw)
		}
		return x.made(t, bearer, `{"every":"1h","key":"`+me.ID+`","turn":{"agent":"`+agent+`","prompt":"look"}}`).ID
	}
	child := keyWith(t, x.env, x.alice.key.Key, "alices ci", "")
	x.agentBy(t, child.Key, "Ci s")
	timers := map[string]string{"root": timer(token, "Rook"), "alice": timer(x.alice.key.Key, "Painter"), "easel": timer("tok_"+x.easel.Turn, "Sketch"), "ci": timer(child.Key, "Ci s"), "bob": timer(x.bob.key.Key, "Mason")}
	tellDue(t, x.env)
	for _, a := range []struct{ who, bearer, session, sees, removes string }{
		{"the root's Rook", "tok_" + x.rook.Turn, x.rook.Session, "root", ""},
		{"alice's Easel", "tok_" + x.easel.Turn, x.easel.Session, "alice easel", "easel"},
		{"alice's Painter", "tok_" + x.painter.Turn, x.painter.Session, "alice", ""},
		{"Easel's Sketch", "tok_" + x.sketch.Turn, x.sketch.Session, "easel", ""},
		{"alice's own key", child.Key, "", "ci", "ci"},
		{"bob's Mason", "tok_" + x.mason.Turn, x.mason.Session, "bob", ""},
	} {
		_, list := with(t, x.env, a.bearer, "GET", "/api/v0/ons", "")
		stream := ""
		if a.session != "" {
			end := "x.end.t" + a.session
			if _, _, err := x.store.Append(event.Event{ID: end, Kind: event.Kind(end), Session: a.session, Time: x.at}); err != nil {
				t.Fatal(err)
			}
			stream = streamUntil(t, x.env, a.bearer, end)
		}
		_, none := with(t, x.env, a.bearer, "DELETE", "/api/v0/ons/on_0000000000000000", "")
		for of, id := range timers {
			sees := slices.Contains(strings.Fields(a.sees), of)
			if strings.Contains(list, id) != sees || a.session != "" && strings.Contains(stream, id) != sees {
				t.Errorf("%s, %s's timer: listed %v, in the stream %v, want %v", a.who, of, strings.Contains(list, id), strings.Contains(stream, id), sees)
			}
			if slices.Contains(strings.Fields(a.removes), of) {
				continue
			}
			code, raw := with(t, x.env, a.bearer, "DELETE", "/api/v0/ons/"+id, "")
			if want := map[bool]int{true: http.StatusForbidden, false: http.StatusNotFound}[sees]; code != want || !sees && raw != none {
				t.Errorf("%s removes %s's timer: %d %s, want %d", a.who, of, code, raw, want)
			}
		}
	}
}
