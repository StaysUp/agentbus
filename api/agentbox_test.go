package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/agents/agentstest"
	"github.com/staysup/agentbus/packages/packagestest"
	"github.com/staysup/agentbus/queue"
)

// Every agent runs without the box, and every reply says so, whatever word the
// request names. A word is taken with a warning that it is not used;
// leaving it out, or null, says nothing.
func TestEveryAgentIsMadeWithNoBox(t *testing.T) {
	t.Parallel()
	const byHand = `"harness":"claude","access":"subscription","mode":"direct"`
	e := newJobsEnv(t)
	withAgents(t, e)
	for i, c := range []struct {
		name, body string
		warns      bool
	}{
		{"not said", ``, false},
		{"null", `,"box":null`, false},
		{"none", `,"box":"none"`, true},
		{"empty, which was the box", `,"box":""`, true},
		{"asker", `,"box":"asker"`, true},
	} {
		check := func(how string, ag SavedAgent) {
			t.Helper()
			said := strings.Join(ag.Warnings, "; ")
			if want := map[bool]string{true: boxNotUsed}[c.warns]; ag.Box != "none" || said != want {
				t.Errorf("%s, %s: box %q, warnings %q; want none, %q", how, c.name, ag.Box, said, want)
			}
			if stored, err := e.api.cfg.Agents.Get(ag.ID); err != nil || stored.Box != "none" {
				t.Errorf("%s, %s: stored box %q, %v", how, c.name, stored.Box, err)
			}
		}
		made := saveAgent(t, e, "POST", "/api/v0/agents", packagestest.Agent(fmt.Sprintf(`{"name":"A%d",%s%s}`, i, byHand, c.body)))
		check("made", made)
		check("edited", saveAgent(t, e, "PUT", "/api/v0/agents/"+string(made.ID), fmt.Sprintf(`{"name":"A%d","harness":"claude","access":"subscription"%s}`, i, c.body)))
	}
	// A package's agent names no box of its own: the request beside it may.
	servePackage(t, e, "1", roleNeeds)
	for body, warns := range map[string]string{``: "", `,"box":"none"`: boxNotUsed} {
		ag := saveAgent(t, e, "POST", "/api/v0/agents", fmt.Sprintf(`{"from":{"package":"test_role"},"name":"Role %d"%s}`, len(body), body))
		if said := strings.Join(ag.Warnings, "; "); ag.Box != "none" || strings.Contains(said, "box: AgentBus takes") != (warns != "") || !strings.Contains(said, warns) {
			t.Errorf("a package with %q: box %q, warnings %q; want none, %q", body, ag.Box, ag.Warnings, warns)
		}
	}
}

// Another word is refused, as before.
func TestABoxNobodyKnowsIsRefused(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	code, raw := with(t, e, token, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"B","harness":"claude","access":"subscription","mode":"direct","box":"wall"}`))
	var no struct{ Error string }
	if json.Unmarshal([]byte(raw), &no) != nil || code != http.StatusBadRequest || !strings.HasPrefix(no.Error, `box must be none, asker or ""`) {
		t.Fatalf("%d %s", code, raw)
	}
}

// An agent stored with a box, or with the asker's, keeps its id, its key and its home. Its
// replies say it has none, its turns run in none, and no edit rewrites the stored word.
func TestAnAgentStoredWithABoxRunsWithNone(t *testing.T) {
	t.Parallel()
	for _, word := range []string{"", "asker"} {
		e := newJobsEnv(t)
		withAgents(t, e)
		was := saveAgent(t, e, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"Old","harness":"claude","access":"subscription","mode":"direct","home":"agent"}`))
		_, e.api.cfg.Agents = agentstest.SavedBoxed(t, e.q, e.api.cfg.Agents, was.ID, word)
		_, raw := with(t, e, token, "GET", "/api/v0/agents/"+string(was.ID), "")
		var got SavedAgent
		if json.Unmarshal([]byte(raw), &got) != nil || got.ID != was.ID || got.KeyID != was.KeyID || got.Home != "agent" || got.Box != "none" {
			t.Errorf("stored %q: read as %s", word, raw)
		}
		turn := startTurnOf(t, e, e.newSession(t, t.TempDir(), false), was.ID)
		jobs, err := e.q.JobsByTurns(queue.DefaultTeam, []string{turn})
		if err != nil {
			t.Fatal(err)
		}
		if sp := jobs[turn].Spec; sp.AgentBox != "none" || sp.AgentID != was.ID || sp.AgentHome != queue.HomeAgent {
			t.Errorf("stored %q: its turn: %+v", word, sp)
		}
		saveAgent(t, e, "PUT", "/api/v0/agents/"+string(was.ID), `{"name":"Newer","harness":"claude","access":"subscription","home":"agent"}`)
		if after, err := e.api.cfg.Agents.Get(was.ID); err != nil || after.Name != "Newer" || after.Box != word {
			t.Errorf("stored %q: after an edit %+v, %v", word, after, err)
		}
	}
}

// A key that does not allow running without the box stops no agent (0.7.9). The
// reply that makes or changes it says so, and names the agents that run all the same.
func TestAKeyThatWantsTheBoxSaysItStopsNoAgent(t *testing.T) {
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
	if len(lead.Warnings) != 0 {
		t.Errorf("an agent on a key that is not narrowed: %q", lead.Warnings)
	}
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
	const says = `box: the key does not allow running without the box (forbid permissions), and there is no box since 0.7.9. ` +
		`It stops none of its agents: Lead can run without the box. Add "except": ["box"] to that line to end this warning`
	for _, id := range []string{lead.KeyID, above.ID} {
		if got := change(id, permissions); got != says {
			t.Errorf("%s: %q, want %q", id, got, says)
		}
		if got := change(id, but); got != "" {
			t.Errorf("%s, box left out: %q, want no warning", id, got)
		}
	}
	// The agent it stops nothing of runs: its turn is taken and starts.
	change(above.ID, permissions)
	if turn := startTurnOf(t, e, e.newSession(t, t.TempDir(), false), lead.ID); turn == "" {
		t.Error("its turn did not start")
	}
	// An agent made under such a key is told of itself.
	const own = "It does not stop the agent."
	change(above.ID, `{"forbid":[{"action":"box"}]}`)
	if ag := made("Under", ""); len(ag.Warnings) != 1 || !strings.Contains(ag.Warnings[0], own) {
		t.Errorf("made under it: %q", ag.Warnings)
	}
	change(above.ID, `{}`)
	if ag := made("Own lines", `,"policy":{"forbid":[{"action":"box"}]}`); len(ag.Warnings) != 1 || !strings.Contains(ag.Warnings[0], "(forbid box)") || !strings.Contains(ag.Warnings[0], own) {
		t.Errorf("made with its own line: %q", ag.Warnings)
	}
	// Many are not all named.
	for i := range 6 {
		made(fmt.Sprintf("More %d", i), "")
	}
	if got := change(above.ID, permissions); !strings.Contains(got, "none of its agents: Lead, Under, Own lines, More 0, More 1 and 4 more can run") {
		t.Errorf("many: %q", got)
	}
	// A key with no agent says it of a line on box itself, and not of a wider one.
	for policy, want := range map[string]string{
		`{"forbid":[{"action":"box"}]}`:                  "(forbid box), and there is no box since 0.7.9. It will stop no agent. Take that line off the key to end this warning",
		`{"forbid":[{"action":"box","on":"Box::none"}]}`: "(forbid box)",
		permissions:                     "",
		`{"allow":[{"action":"read"}]}`: "",
		`{"allow":[{"action":"box","on":"Box::none"}]}`: "",
	} {
		code, raw := with(t, e, token, "POST", "/api/v0/keys", `{"name":"k","policy":`+policy+`}`)
		var k KeyView
		if code != http.StatusCreated || json.Unmarshal([]byte(raw), &k) != nil {
			t.Fatalf("%s: %d %s", policy, code, raw)
		}
		if said := strings.Join(k.Warnings, "; "); (want == "") != (said == "") || !strings.Contains(said, want) {
			t.Errorf("a key with %s: %q, want %q", policy, said, want)
		}
	}
}

// It names no agent the caller may not read, only how many.
func TestAKeyThatWantsTheBoxNamesNoAgentUnread(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	saveAgent(t, e, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"Hidden","harness":"claude","access":"subscription","mode":"direct"}`))
	blind := keyWith(t, e, token, "blind", `"policy":{"forbid":[{"action":"read","on":"Agent::**"}]}`)
	code, raw := with(t, e, blind.Key, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"Below","harness":"claude","access":"subscription","mode":"direct"}`))
	var ag SavedAgent
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &ag) != nil || ag.KeyID == "" {
		t.Fatalf("%d %s", code, raw)
	}
	code, raw = with(t, e, blind.Key, "PATCH", "/api/v0/keys/"+ag.KeyID, `{"version":1,"policy":{"forbid":[{"action":"permissions"}]}}`)
	if code != http.StatusOK || strings.Contains(raw, "Below") || strings.Contains(raw, "Hidden") || !strings.Contains(raw, "none of its agents: 1 agent can run without the box") {
		t.Errorf("%d %s", code, raw)
	}
}

// up says at its start which agents have such a key, and nothing when none has.
func TestWhatUpSaysOfKeysThatWantTheBox(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	say := func() string { return BoxKeysSay(e.api.cfg.Agents.List(), e.api.cfg.Keys.Chain) }
	saveAgent(t, e, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"Free","harness":"claude","access":"subscription","mode":"direct"}`))
	if got := say(); got != "" {
		t.Errorf("no such key: %q", got)
	}
	saveAgent(t, e, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"Lead","harness":"claude","access":"subscription","mode":"direct","policy":{"forbid":[{"action":"permissions"}]}}`))
	if got := say(); !strings.HasPrefix(got, "The keys of these agents do not allow running without the box: Lead. There is no box since 0.7.9, so they run without it. ") {
		t.Errorf("one such key: %q", got)
	}
}
