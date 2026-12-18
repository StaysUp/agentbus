package agents

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/settings"
)

// old014 is an agent as 0.6.14 stored it: no mode.
func old014(t *testing.T, db *settings.DB, id ids.AgentID, name string) {
	t.Helper()
	b, err := json.Marshal(map[string]any{"id": id, "name": name, "harness": Claude, "access": Subscription,
		"owner": testOwner, "created": fixed(), "updated": fixed()})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetAgent(settings.AgentRow{ID: string(id), Data: b}, []string{string(id)}); err != nil {
		t.Fatal(err)
	}
}

// modesOf is each agent's mode as the store keeps it, before List and Get
// answer an empty one as DefaultMode, so a test sees which have none.
func modesOf(s *Store) map[ids.AgentID]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[ids.AgentID]string{}
	for _, a := range s.list {
		out[a.ID] = a.Mode
	}
	return out
}

// A new agent needs a mode: one with none, or a word that names no mode, is
// refused with BadMode and nothing is stored. An update that names none
// keeps the agent's mode.
func TestAgentModeOnCreateAndUpdate(t *testing.T) {
	s, db := openAt(t, t.TempDir())
	listed := len(s.List())
	for _, m := range []string{"", "admin"} {
		var bad *Invalid
		if _, err := s.Create(Fields{Name: "Plain", Harness: Claude, Access: Subscription, Mode: m}); !errors.As(err, &bad) || bad.Why != BadMode {
			t.Fatalf("a new agent with mode %q: %v, want %q", m, err, BadMode)
		}
	}
	if rows, _ := db.Agents(); len(rows) != 0 || len(s.List()) != listed {
		t.Fatalf("a refused agent was saved: rows %+v, list %+v", rows, s.List())
	}
	b, err := s.Create(Fields{Name: "Lead", Harness: Claude, Access: Subscription, Mode: settings.ModeDirect})
	if err != nil || b.Mode != settings.ModeDirect {
		t.Fatalf("a direct agent: %q %v", b.Mode, err)
	}
	if b, err = s.Update(b.ID, Fields{Name: "Lead two", Harness: Claude, Access: Subscription}); err != nil || b.Mode != settings.ModeDirect {
		t.Fatalf("an update naming no mode: %q %v, want direct kept", b.Mode, err)
	}
	if b, err = s.Update(b.ID, Fields{Name: "Lead two", Harness: Claude, Access: Subscription, Mode: settings.ModeSandbox}); err != nil || b.Mode != settings.ModeSandbox {
		t.Fatalf("an update to sandbox: %q %v", b.Mode, err)
	}
}

// A default agent with no stored row has no mode. Get and List answer it as
// DefaultMode, so its turns are never held to nothing.
func TestAgentWithNoModeReadsAsTheDefault(t *testing.T) {
	s, _ := openAt(t, t.TempDir())
	a, err := s.Get("claude")
	if err != nil {
		t.Fatal(err)
	}
	if a.Mode != DefaultMode {
		t.Fatalf("Get: the default claude has mode %q, want %q", a.Mode, DefaultMode)
	}
	for _, a := range s.List() {
		if a.Mode != DefaultMode {
			t.Fatalf("List: %s has mode %q, want %q", a.ID, a.Mode, DefaultMode)
		}
	}
}

// An update that sends no mode keeps the agent's effective one: a default
// agent with no stored mode stays copy, never empty.
func TestUpdateWithNoModeKeepsTheDefault(t *testing.T) {
	s, _ := openAt(t, t.TempDir())
	a, err := s.Get("claude")
	if err != nil {
		t.Fatal(err)
	}
	desc := "edited"
	got, err := s.Update(a.ID, Fields{Name: a.Name, Description: &desc, Harness: a.Harness, Access: a.Access})
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode != DefaultMode || modesOf(s)["claude"] != DefaultMode {
		t.Fatalf("after an update with no mode: %q, stored %q, want %q", got.Mode, modesOf(s)["claude"], DefaultMode)
	}
}
