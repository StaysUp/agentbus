// Package agentstest gives a test an agent saved in Copy mode, one saved
// before 0.7.8 with no login (SavedBefore), or one saved with a box (SavedBoxed). Copy is retired (0.7.7): no agent
// is made or changed to mode copy any more, and one saved in it before keeps
// it. A test of how such an agent goes on gets one the way one exists now: its
// row in the agents' store (agents.Backend) rewritten, then read back by
// agents.Open as control reads it at its start. Nothing in the product writes
// an agent so. Only tests import this package.
package agentstest

import (
	"encoding/json"
	"testing"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/settings"
)

// SavedCopy makes the saved agent id of s, in b, one saved in Copy mode, as a
// release before 0.7.7 saved it, and answers the agents read again from b, as a
// start of control reads them. Its key keeps its lines. The test uses the answer in
// place of s.
func SavedCopy(t testing.TB, b agents.Backend, s *agents.Store, id ids.AgentID) (agents.Agent, *agents.Store) {
	t.Helper()
	ag, err := s.Get(id)
	if err != nil {
		t.Fatalf("agentstest: %v", err)
	}
	ag.Mode = settings.ModeCopy
	data, err := json.Marshal(ag)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetAgentAt(string(id), data, agentrow.Change{Keys: []string{string(id) + ".mode"}}); err != nil {
		t.Fatalf("agentstest: the agent could not be saved in Copy mode: %v", err)
	}
	again, err := agents.Open(b, ag.Owner, nil)
	if err != nil {
		t.Fatalf("agentstest: the agents could not be read again: %v", err)
	}
	ag, err = again.Get(id)
	if err != nil || ag.Mode != settings.ModeCopy {
		t.Fatalf("agentstest: read again: %+v %v, want mode copy", ag, err)
	}
	return ag, again
}

// SavedBefore makes the saved agent id of s, in b, one saved before 0.7.8,
// which wrote no login and no memory, and answers the agents read again from
// b, as a start of control reads them. An agent with home agent saved so runs
// on a login of its home's own, as before. The test uses the answer in place
// of s.
func SavedBefore(t testing.TB, b agents.Backend, s *agents.Store, id ids.AgentID) (agents.Agent, *agents.Store) {
	t.Helper()
	ag, err := s.Get(id)
	if err != nil {
		t.Fatalf("agentstest: %v", err)
	}
	ag.Login, ag.Memory = "", nil
	data, err := json.Marshal(ag)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetAgentAt(string(id), data, agentrow.Change{Keys: []string{string(id) + ".login"}}); err != nil {
		t.Fatalf("agentstest: the agent could not be saved as before 0.7.8: %v", err)
	}
	again, err := agents.Open(b, ag.Owner, nil)
	if err != nil {
		t.Fatalf("agentstest: the agents could not be read again: %v", err)
	}
	ag, err = again.Get(id)
	if err != nil || ag.Login != "" {
		t.Fatalf("agentstest: read again: %+v %v, want no login", ag, err)
	}
	return ag, again
}

// SavedBoxed makes the saved agent id of s, in b, one a release before 0.8
// saved with box word: "" for the box, asker or none. It answers the agents read
// again from b, as a start of control reads them, and the row as it was written.
func SavedBoxed(t testing.TB, b agents.Backend, s *agents.Store, id ids.AgentID, word string) (row json.RawMessage, again *agents.Store) {
	t.Helper()
	ag, err := s.Get(id)
	if err != nil {
		t.Fatalf("agentstest: %v", err)
	}
	data, err := json.Marshal(ag)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if word != "" { // such a release left an empty one out
		fields["box"] = word
	}
	if row, err = json.Marshal(fields); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetAgentAt(string(id), row, agentrow.Change{Keys: []string{string(id) + ".box"}}); err != nil {
		t.Fatalf("agentstest: the agent could not be saved with box %q: %v", word, err)
	}
	if again, err = agents.Open(b, ag.Owner, nil); err != nil {
		t.Fatalf("agentstest: the agents could not be read again: %v", err)
	}
	return row, again
}
