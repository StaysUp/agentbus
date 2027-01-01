package api

import (
	"encoding/json"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/ids"
)

// namedAgent is an agent as a view of the record names it.
type namedAgent struct {
	name    string // "" for one that was never saved, such as a harness's own
	removed bool
	told    bool // the caller may read the agent
}

// namedAgents gives the agent of an id, a removed one too, as c may read it:
// listAgents on it, by its name, or by its id when it has none, and by its id as
// well once it is removed, since another agent may have its name since. It reads
// the agents once, whatever is asked of it.
func (a *API) namedAgents(c *caller) (func(id string) namedAgent, error) {
	known := map[string]namedAgent{}
	if a.cfg.Queue != nil {
		rows, err := a.cfg.Queue.Agents()
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			var d struct {
				Name string `json:"name"`
			}
			// One whose data cannot be read is known by its id.
			_ = json.Unmarshal(r.Data, &d)
			known[r.ID] = namedAgent{name: d.Name, removed: r.State == agentrow.Removed}
		}
	}
	return func(id string) namedAgent {
		g := known[id]
		g.told = c.keeps("listAgents", c.agent(ids.AgentID(id)))
		return g
	}, nil
}

// withAgentNames puts on each of rows its agent's name, for a caller that may
// read the agent: read now, in one read for them all, and never stored. An
// answer that goes into the record names none (caller.saved): others read it
// there, who may not read the agent.
func (a *API) withAgentNames(c *caller, rows []*Session) error {
	if a.cfg.Queue == nil || len(rows) == 0 || c.saved {
		return nil
	}
	of, err := a.namedAgents(c)
	if err != nil {
		return err
	}
	for _, s := range rows {
		if s.AgentID == "" {
			continue
		}
		if g := of(s.AgentID); g.told {
			s.AgentName = g.name
		}
	}
	return nil
}
