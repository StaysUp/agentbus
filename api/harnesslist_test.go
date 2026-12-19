package api

import (
	"encoding/json"
	"testing"

	"github.com/staysup/agentbus/agents"
)

// Every harness the description lists for a saved agent can be saved, on an
// access it lists. The shell, a harness with no model, is named on a turn
// (agent shell) and never saved, so the list leaves it out.
func TestAgentRequestHarnessesCanBeSaved(t *testing.T) {
	req := loadSpec(t).Components.Schemas["AgentRequest"].Value
	for _, h := range req.Properties["harness"].Value.Enum {
		saved := false
		for _, a := range req.Properties["access"].Value.Enum {
			with := agents.Fields{Name: "n", Harness: h.(string), Access: a.(string), Model: "vendor/model"}
			without := agents.Fields{Name: "n", Harness: h.(string), Access: a.(string)}
			saved = saved || agents.Check(&with) == "" || agents.Check(&without) == ""
		}
		if !saved {
			t.Errorf("the description lists harness %q for a saved agent, and no access it lists saves one", h)
		}
	}
}

// GET /api/v0/harnesses answers what the description says of it: a list where
// it says a list, never null. The shell's one access offers no models, and
// sent null for them.
func TestHarnessesReplyMatchesDescription(t *testing.T) {
	e := newEnv(t)
	resp, body := do(t, e.req(t, "GET", "/api/v0/harnesses", nil))
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	var reply any
	if err := json.Unmarshal([]byte(body), &reply); err != nil {
		t.Fatal(err)
	}
	if err := loadSpec(t).Components.Schemas["HarnessList"].Value.VisitJSON(reply); err != nil {
		t.Errorf("the reply is not what the description says: %v", err)
	}
}
