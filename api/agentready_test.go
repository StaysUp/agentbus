package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// An agent whose key has ended takes no turn, and its read says so: not ready,
// in the words its turns are refused with.
func TestAnAgentWhoseKeyEndedIsNotReady(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	withAgents(t, e)
	held := makeKeyAs(t, e, token, "held")
	code, raw := with(t, e, held.Key, "POST", "/api/v0/agents", `{"name":"Lead","from":{"package":"claude"},"access":"subscription","mode":"direct","box":"none"}`)
	var ag SavedAgent
	if code != http.StatusCreated || json.Unmarshal([]byte(raw), &ag) != nil || ag.ID == "" {
		t.Fatalf("make the agent: %d %s", code, raw)
	}
	if code, raw := with(t, e, token, "DELETE", "/api/v0/keys/"+held.ID, ""); code != http.StatusNoContent {
		t.Fatalf("revoke the key that made it: %d %s", code, raw)
	}
	resp, raw := do(t, e.req(t, "POST", "/api/v0/turns", strings.NewReader(fmt.Sprintf(`{"agent":%q,"prompt":"go on"}`, ag.ID))))
	var no struct{ Error string }
	if resp.StatusCode != http.StatusForbidden || json.Unmarshal([]byte(raw), &no) != nil || no.Error == "" {
		t.Fatalf("a turn on the agent: %d %s, want 403", resp.StatusCode, raw)
	}
	var one SavedAgent
	var list AgentList
	if getJSON(t, e, "/api/v0/agents/"+string(ag.ID), &one) != http.StatusOK || getJSON(t, e, "/api/v0/agents", &list) != http.StatusOK {
		t.Fatal("read the agent")
	}
	read := []SavedAgent{one}
	for _, a := range list.Agents {
		if a.ID == ag.ID {
			read = append(read, a)
		}
	}
	if len(read) != 2 {
		t.Fatalf("the list has no agent %s", ag.ID)
	}
	for _, got := range read {
		if got.Ready || got.Why != no.Error {
			t.Errorf("ready %v, why %q, want false, %q", got.Ready, got.Why, no.Error)
		}
	}
}
