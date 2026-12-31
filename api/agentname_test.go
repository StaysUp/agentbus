package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

// Cockpit #394: a session names its agent on the list and on its own, and
// still does once the agent is removed. A key that may not read the agent
// (listAgents, as for costs) gets the session with no name, whether the key
// names the agent by its name or, once it is removed, by its id. A command
// session has no saved agent, and no name. Nothing is stored for it.
func TestASessionNamesItsAgentOnceRemovedToo(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	open := func(agent string) string {
		t.Helper()
		id := e.newSession(t, t.TempDir(), false)
		if resp, raw := do(t, e.req(t, "POST", "/api/v0/turns", strings.NewReader(fmt.Sprintf(`{"session":%q,"agent":%q,"prompt":"hi"}`, id, agent)))); resp.StatusCode != http.StatusAccepted {
			t.Fatalf("a turn of %s: %d %s", agent, resp.StatusCode, raw)
		}
		return id
	}
	builder := saveWorker(t, e, `{"name":"Builder","harness":"claude","access":"subscription","mode":"direct"}`)
	writer := saveWorker(t, e, `{"name":"Writer","harness":"claude","access":"subscription","mode":"direct"}`)
	built, written, command := open(string(builder.ID)), open(string(writer.ID)), open("shell")
	noName := keyWith(t, e, token, "no Builder", `"policy":{"forbid":[{"action":"read","on":"Agent::Builder"}]}`).Key
	noID := keyWith(t, e, token, "no id", fmt.Sprintf(`"policy":{"forbid":[{"action":"read","on":"Agent::%s"}]}`, builder.ID)).Key
	noAgents := keyWith(t, e, token, "no agents", `"policy":{"forbid":[{"action":"listAgents"}]}`).Key

	check := func(when, key string, want map[string]string) {
		t.Helper()
		type row struct {
			ID   string  `json:"id"`
			Name *string `json:"agent_name"`
		}
		same := func(where string, r row) {
			t.Helper()
			if name, named := want[r.ID]; named != (r.Name != nil) || named && *r.Name != name {
				t.Errorf("%s, %s: session %s has agent_name %v, want %q (sent %v)", when, where, r.ID, r.Name, name, named)
			}
		}
		code, raw := with(t, e, key, "GET", "/api/v0/sessions", "")
		var page struct{ Sessions []row }
		if code != http.StatusOK || json.Unmarshal([]byte(raw), &page) != nil || len(page.Sessions) != 3 {
			t.Fatalf("%s: the list: %d %s", when, code, raw)
		}
		for _, r := range page.Sessions {
			same("the list", r)
		}
		for _, id := range []string{built, written, command} {
			code, raw := with(t, e, key, "GET", "/api/v0/sessions/"+id, "")
			var one struct{ Session row }
			if code != http.StatusOK || json.Unmarshal([]byte(raw), &one) != nil || one.Session.ID != id {
				t.Fatalf("%s: session %s: %d %s", when, id, code, raw)
			}
			same("alone", one.Session)
		}
	}
	both, writers := map[string]string{built: "Builder", written: "Writer"}, map[string]string{written: "Writer"}
	check("saved", token, both)
	check("saved, the name forbidden", noName, writers)
	check("saved, no agents", noAgents, nil)

	if code, raw := with(t, e, token, "DELETE", "/api/v0/agents/"+string(builder.ID), ""); code/100 != 2 {
		t.Fatalf("remove the agent: %d %s", code, raw)
	}
	check("removed", token, both)
	check("removed, the name forbidden", noName, writers)
	check("removed, the id forbidden", noID, writers)
	check("removed, no agents", noAgents, nil)

	for _, ev := range eventsOf(t, e) {
		if b, _ := json.Marshal(ev); ev.Kind == event.SessionAgent && strings.Contains(string(b), "Builder") {
			t.Errorf("the name is stored: %s", b)
		}
	}
}

// An automation's step reads the sessions with a key that may read their agent,
// and the run keeps the answers for others: no agent's name is in them (review
// P1 of #949).
func TestARunKeepsNoSessionsAgentName(t *testing.T) {
	t.Parallel()
	x := newAutoEnv(t)
	ag := saveAgent(t, x.env, "POST", "/api/v0/agents", withFile(porter(`{"runner":[{"name":"samtool","how":"h"}]}`, ""), `,"name":"Zebrafinch"`))
	_, turn, raw := postTurnBody(t, x.env, `{"agent":"`+string(ag.ID)+`","prompt":"hi"}`)
	if turn.Session == "" {
		t.Fatalf("no session: %s", raw)
	}
	session := string(turn.Session)
	if code, raw := with(t, x.env, token, "GET", "/api/v0/sessions/"+session, ""); code != http.StatusOK || !strings.Contains(raw, `"agent_name":"Zebrafinch"`) {
		t.Fatalf("the person is not told the name: %d %s", code, raw)
	}
	x.add(t, "package: look\nkind: automation\nversion: 1\ntitle: L\ndescription: L.\non: {call: {}}\nsteps:\n"+
		"  - {id: one, uses: call_api, with: {method: GET, path: /api/v0/sessions/"+session+"}}\n"+
		"  - {id: list, uses: call_api, with: {method: GET, path: /api/v0/sessions}}\n")
	run := x.run(t, token, "look", `{}`)
	x.want(t, run, "completed", "completed", "completed")
	code, kept := with(t, x.env, token, "GET", "/api/v0/automations/runs/"+run, "")
	if code != http.StatusOK || strings.Count(kept, session) < 2 || strings.Contains(kept, "Zebrafinch") || strings.Contains(kept, "agent_name") {
		t.Errorf("the run keeps: %d %s", code, kept)
	}
}
