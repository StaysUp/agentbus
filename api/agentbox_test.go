package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/packages/packagestest"
)

// theBox is what an agent's box is told as: "none", or "the box" for the word
// that is not there.
func theBox(ag SavedAgent) string {
	if ag.Box == "" {
		return "the box"
	}
	return ag.Box
}

// A new agent runs without the box, by hand and from a package, unless the body
// says otherwise or its key refuses that. Then it has the box, and the reply says
// why: a turn of it with none would only end failed.
func TestANewAgentHasNoBox(t *testing.T) {
	t.Parallel()
	const goes = "The box goes in 0.7.9"
	const permissions = `{"policy":{"forbid":[{"action":"permissions"}]}}`
	const but = `{"policy":{"forbid":[{"action":"permissions","except":["box"]}]}}`
	const byHand = `"harness":"claude","access":"subscription","mode":"direct"`
	e := newJobsEnv(t)
	withAgents(t, e)
	narrow := keyWith(t, e, token, "narrow", `"policy":{"forbid":[{"action":"box"}]}`)
	for i, c := range []struct {
		name, who, needs, body, box, warns string
	}{
		{"by hand", token, "", byHand, "none", ""},
		{"box null is not said", token, "", byHand + `,"box":null`, "none", ""},
		{"box none", token, "", byHand + `,"box":"none"`, "none", ""},
		{"box said empty", token, "", byHand + `,"box":""`, "the box", "box: The box goes in 0.7.9"},
		{"box asker", token, "", byHand + `,"box":"asker"`, "asker", "box: The box goes in 0.7.9"},
		{"its lines forbid permissions", token, "", byHand + `,"policy":{"forbid":[{"action":"permissions"}]}`, "the box", "its key does not allow running without it: forbid permissions. " + goes},
		{"its lines forbid permissions, but box", token, "", byHand + `,"policy":{"forbid":[{"action":"permissions","except":["box"]}]}`, "none", ""},
		{"its lines allow and leave box out", token, "", byHand + `,"policy":{"allow":[{"action":"read"}]}`, "the box", "no allow matches. " + goes},
		{"its maker's key forbids box", narrow.Key, "", byHand, "the box", "its key does not allow running without it: forbid box. " + goes},
		{"from a package", token, but, `"from":{"package":"test_role"}`, "none", ""},
		{"from a package that forbids permissions", token, permissions, `"from":{"package":"test_role"}`, "the box", "forbid permissions. " + goes},
		{"from a package, box said empty", token, but, `"from":{"package":"test_role"},"box":""`, "the box", "box: The box goes in 0.7.9"},
	} {
		if c.needs != "" {
			servePackage(t, e, "1", c.needs)
		}
		code, raw := with(t, e, c.who, "POST", "/api/v0/agents", packagestest.Agent(fmt.Sprintf(`{"name":"A%d",%s}`, i, c.body)))
		var ag SavedAgent
		if code != http.StatusCreated || json.Unmarshal([]byte(raw), &ag) != nil {
			t.Errorf("%s: %d %s", c.name, code, raw)
			continue
		}
		said := strings.Join(ag.Warnings, "; ")
		if theBox(ag) != c.box || (c.warns == "") != (said == "") || !strings.Contains(said, c.warns) || strings.Contains(said, "key_") {
			t.Errorf("%s: %s, warnings %q; want %s, %q", c.name, theBox(ag), said, c.box, c.warns)
		}
		// What it reads back is what the reply said.
		if stored, err := e.api.cfg.Agents.Get(ag.ID); err != nil || stored.Box != ag.Box {
			t.Errorf("%s: stored box %q, %v; the reply said %q", c.name, stored.Box, err, ag.Box)
		}
	}
}

// The refusal of a box nobody knows says what to send for each, and each does that.
func TestABoxNobodyKnowsIsToldTheWords(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	make := func(box string) (int, string) {
		return with(t, e, token, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"B`+box+`","harness":"claude","access":"subscription","mode":"direct","box":"`+box+`"}`))
	}
	code, raw := make("wall")
	var no struct{ Error string }
	if json.Unmarshal([]byte(raw), &no) != nil || code != http.StatusBadRequest || no.Error != `box must be none or asker, or "" for the box, which goes in 0.7.9` {
		t.Fatalf("%d %s", code, raw)
	}
	for word, want := range map[string]string{"none": "none", "asker": "asker", "": "the box"} {
		var ag SavedAgent
		if code, raw := make(word); code != http.StatusCreated || json.Unmarshal([]byte(raw), &ag) != nil || theBox(ag) != want {
			t.Errorf("%q: %d %s, want %s", word, code, raw, want)
		}
	}
}

// An agent saved before has no word of the box, and that is the box: an edit
// that says nothing of it changes nothing.
func TestAnAgentSavedBeforeKeepsItsBox(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	old, err := e.api.cfg.Agents.Create(agents.Fields{Name: "Old", Harness: "claude", Access: "subscription", Mode: "direct"})
	if err != nil || old.Box != "" {
		t.Fatalf("%+v, %v", old, err)
	}
	got := saveAgent(t, e, "PUT", "/api/v0/agents/"+string(old.ID), `{"name":"Old, edited","harness":"claude","access":"subscription","model":"m-two"}`)
	if theBox(got) != "the box" || len(got.Warnings) != 0 {
		t.Errorf("edited: %s, warnings %q", theBox(got), got.Warnings)
	}
}

// A turn in the box makes an agent: it has the box too, and the reply says why.
// Else an agent would leave its box by making another. Without the word, that is:
// one whose key may say box none says it, as before. A turn with no box makes
// one with none.
func TestAnAgentMadeInTheBoxHasIt(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	jobTurnTokens(e)
	const kind = `"harness":"claude","access":"subscription","mode":"direct"`
	for _, c := range []struct{ maker, box, warns string }{
		{"", "the box", "the turn that made it runs in the box. The box goes in 0.7.9"},
		{"none", "none", ""},
	} {
		maker := saveAgent(t, e, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"Maker `+c.maker+`",`+kind+`,"box":"`+c.maker+`"}`))
		turn := startTurnOf(t, e, e.newSession(t, t.TempDir(), false), maker.ID)
		make := func(name, more string) SavedAgent {
			t.Helper()
			code, raw := with(t, e, "tok_"+turn, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"`+name+c.maker+`",`+kind+more+`}`))
			var ag SavedAgent
			if code != http.StatusCreated || json.Unmarshal([]byte(raw), &ag) != nil {
				t.Fatalf("made by a turn of box %q: %d %s", c.maker, code, raw)
			}
			return ag
		}
		ag := make("Made", "")
		if said := strings.Join(ag.Warnings, "; "); theBox(ag) != c.box || (c.warns == "") != (said == "") || !strings.Contains(said, c.warns) {
			t.Errorf("made by a turn of box %q: %s, warnings %q; want %s, %q", c.maker, theBox(ag), said, c.box, c.warns)
		}
		if ag := make("Asked", `,"box":"none"`); ag.Box != "none" {
			t.Errorf("box none said by a turn of box %q: %s", c.maker, theBox(ag))
		}
	}
}

// box is kept by an edit that leaves it out and taken back by an empty one. The
// reply says when it will not give a turn with no box: the agent works in a copy,
// or its key has lost the line.
func TestAnAgentsBox(t *testing.T) {
	e := newJobsEnv(t)
	withAgents(t, e)
	const start = `{"name":"Lead","harness":"claude","access":"subscription"`
	send := func(method, path, rest string, code int, box, warns string) SavedAgent {
		t.Helper()
		body := start + rest + `}`
		if method == "POST" {
			body = packagestest.Agent(body)
		}
		resp, raw := do(t, e.req(t, method, path, strings.NewReader(body)))
		var got SavedAgent
		if resp.StatusCode != code || json.Unmarshal([]byte(raw), &got) != nil {
			t.Fatalf("%s %s: %d %s", method, rest, resp.StatusCode, raw)
		}
		if said := strings.Join(got.Warnings, "; "); got.Box != box || (warns == "") != (said == "") || !strings.Contains(said, warns) {
			t.Errorf("%s %s: box %q, warnings %q; want %q, %q", method, rest, got.Box, said, box, warns)
		}
		return got
	}
	const agents = "/api/v0/agents"
	made := send("POST", agents, `,"mode":"direct","box":"none"`, http.StatusCreated, "none", "")
	path := agents + "/" + string(made.ID)
	send("PUT", path, ``, http.StatusOK, "none", "")
	// One saved in Copy mode, by a release before 0.7.7, is edited like any.
	e.copyAgent(t, made.ID)
	send("PUT", path, `,"mode":"copy"`, http.StatusOK, "none", "")
	// Back in the box, for as long as there is one.
	send("PUT", path, `,"box":""`, http.StatusOK, "", "box: The box goes in 0.7.9")
	send("PUT", path, ``, http.StatusOK, "", "")
	if resp, _ := do(t, e.req(t, "DELETE", path, nil)); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove: %d", resp.StatusCode)
	}
	send("POST", agents, `,"mode":"direct","box":"none","policy":{"forbid":[{"action":"permissions"}]}`, http.StatusCreated, "none", `forbid permissions. Add "except": ["box"] to that line`)
}

// A line that takes the box's word away from agents that run without it: their
// next turns will end failed, so the reply to the change says which, and the
// cure. The line may be on the agent's own key or on one above it. An agent in
// the box is not named, nor one the caller may not read.
func TestAKeysChangeSaysWhoseTurnsItStops(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	above := makeKeyAs(t, e, token, "above")
	made := func(name, more string) SavedAgent {
		t.Helper()
		code, raw := with(t, e, above.Key, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"`+name+`","harness":"claude","access":"subscription","mode":"direct"`+more+`}`))
		var ag SavedAgent
		if code != http.StatusCreated || json.Unmarshal([]byte(raw), &ag) != nil {
			t.Fatalf("%s: %d %s", name, code, raw)
		}
		return ag
	}
	lead := made("Lead", "")
	made("Boxed", `,"box":""`)
	version := map[string]int{}
	change := func(id, policy string) string {
		t.Helper()
		version[id]++
		code, raw := with(t, e, token, "PATCH", "/api/v0/keys/"+id, fmt.Sprintf(`{"version":%d,"policy":%s}`, version[id], policy))
		var k KeyView
		if code != http.StatusOK || json.Unmarshal([]byte(raw), &k) != nil {
			t.Fatalf("change %s: %d %s", id, code, raw)
		}
		return strings.Join(k.Warnings, "; ")
	}
	const permissions, but = `{"forbid":[{"action":"permissions"}]}`, `{"forbid":[{"action":"permissions","except":["box"]}]}`
	const says = `box: the turns of Lead with no box will end failed under this key: forbid permissions. Add "except": ["box"] to that line`
	for _, id := range []string{lead.KeyID, above.ID} {
		if got := change(id, permissions); got != says {
			t.Errorf("%s: %q, want %q", id, got, says)
		}
		if got := change(id, but); got != "" {
			t.Errorf("%s, box left out: %q, want no warning", id, got)
		}
	}
	// One that runs as its asker does is named too: only its turns with no box end.
	change(above.ID, `{}`)
	asks := made("Asks", `,"box":"asker"`)
	if got := change(asks.KeyID, permissions); got != strings.Replace(says, "Lead", "Asks", 1) {
		t.Errorf("box asker: %q", got)
	}
	change(asks.KeyID, but)
	if resp, _ := do(t, e.req(t, "DELETE", "/api/v0/agents/"+string(asks.ID), nil)); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("remove: %d", resp.StatusCode)
	}
	// Many are not all named.
	for i := range 6 {
		made(fmt.Sprintf("More %d", i), "")
	}
	if got := change(above.ID, permissions); !strings.Contains(got, "the turns of Lead, More 0, More 1, More 2, More 3 and 2 more with no box will end failed") {
		t.Errorf("many: %q", got)
	}
}

// A caller that may not read an agent is not told its name.
func TestAKeysChangeNamesNoAgentUnread(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	lead := saveAgent(t, e, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"Hidden","harness":"claude","access":"subscription","mode":"direct"}`))
	blind := keyWith(t, e, token, "blind", `"policy":{"forbid":[{"action":"read","on":"Agent::**"}]}`)
	code, raw := with(t, e, blind.Key, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"Below","harness":"claude","access":"subscription","mode":"direct"}`))
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, raw)
	}
	// Its own agent it may change, and not read by name.
	var ag SavedAgent
	if json.Unmarshal([]byte(raw), &ag) != nil || ag.KeyID == "" || lead.KeyID == "" {
		t.Fatal(raw)
	}
	code, raw = with(t, e, blind.Key, "PATCH", "/api/v0/keys/"+ag.KeyID, `{"version":1,"policy":{"forbid":[{"action":"permissions"}]}}`)
	if code != http.StatusOK || strings.Contains(raw, "Below") || strings.Contains(raw, "Hidden") || !strings.Contains(raw, "the turns of 1 agent with no box will end failed") {
		t.Errorf("%d %s", code, raw)
	}
}
