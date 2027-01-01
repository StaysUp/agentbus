package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/agents/agentstest"
	"github.com/staysup/agentbus/packages/packagestest"
	"github.com/staysup/agentbus/queue"
)

// box is no field of an agent any more (0.8): a request that names it is refused as
// any unknown field is, by name, whatever its word, and changes nothing. No reply has it.
func TestARequestThatNamesTheBoxIsRefused(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	lead := saveAgent(t, e, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"Lead","harness":"claude","access":"subscription","mode":"direct"}`))
	path := "/api/v0/agents/" + string(lead.ID)
	_, before := with(t, e, token, "GET", "/api/v0/agents", "")
	if strings.Contains(before, `"box"`) {
		t.Errorf("a reply names the box: %s", before)
	}
	for _, box := range []string{`"none"`, `"asker"`, `""`, `null`} {
		for _, c := range []struct{ method, path, body, says string }{
			{"POST", "/api/v0/agents", packagestest.Agent(`{"name":"New","harness":"claude","access":"subscription","mode":"direct","box":` + box + `}`), "box: is not a field of a new agent; the names are lowercase, such as name and key_env"},
			{"PUT", path, `{"name":"Newer","harness":"claude","access":"subscription","box":` + box + `}`, "box: is not a field of an agent"},
		} {
			code, raw := with(t, e, token, c.method, c.path, c.body)
			var no struct{ Error string }
			if json.Unmarshal([]byte(raw), &no) != nil || code != http.StatusBadRequest || no.Error != c.says {
				t.Errorf("%s with box %s: %d %s, want 400 %q", c.method, box, code, raw, c.says)
			}
		}
	}
	if _, after := with(t, e, token, "GET", "/api/v0/agents", ""); after != before {
		t.Errorf("the refused requests changed the agents:\n%s\n%s", before, after)
	}
}

// An agent a release before 0.8 stored, with each word of the box, loads and keeps its id, its key
// and its home; its turns run without the box, and it can be edited. Reading it writes nothing.
func TestAnAgentStoredWithABoxRunsWithNone(t *testing.T) {
	t.Parallel()
	for _, word := range []string{"", "asker", "none"} {
		e := newJobsEnv(t)
		withAgents(t, e)
		was := saveAgent(t, e, "POST", "/api/v0/agents", packagestest.Agent(`{"name":"Old","harness":"claude","access":"subscription","mode":"direct","home":"agent"}`))
		var row json.RawMessage
		row, e.api.cfg.Agents = agentstest.SavedBoxed(t, e.q, e.api.cfg.Agents, was.ID, word)
		_, raw := with(t, e, token, "GET", "/api/v0/agents/"+string(was.ID), "")
		var got SavedAgent
		if json.Unmarshal([]byte(raw), &got) != nil || got.ID != was.ID || got.KeyID != was.KeyID || got.Home != "agent" || strings.Contains(raw, `"box"`) {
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
		rows, err := e.q.Agents()
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.ID == string(was.ID) && string(r.Data) != string(row) {
				t.Errorf("stored %q: its row was rewritten:\n%s\n%s", word, row, r.Data)
			}
		}
		if after := saveAgent(t, e, "PUT", "/api/v0/agents/"+string(was.ID), `{"name":"Newer","harness":"claude","access":"subscription","home":"agent"}`); after.Name != "Newer" || after.KeyID != was.KeyID {
			t.Errorf("stored %q: after an edit %+v", word, after)
		}
	}
}
