package agents

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/settings"
)

func strp(s string) *string { return &s }

// A new agent with a home of its own gets the login its harness and access
// say; one in the person's home gets none. Sent no home, an agent's home is
// its own.
func TestNewAgentsLogin(t *testing.T) {
	s, _ := openAt(t, t.TempDir())
	for i, c := range []struct {
		harness, access, home, want string
	}{
		{Claude, Subscription, HomeAgent, harness.AgentLoginMachine},
		{Codex, Subscription, HomeAgent, harness.AgentLoginHome},
		{"agy", Subscription, HomeAgent, harness.AgentLoginHome},
		{Claude, API, HomeAgent, harness.AgentLoginNone},
		{Claude, Subscription, HomePerson, ""},
		{Claude, Subscription, "", harness.AgentLoginMachine},
		{Codex, Subscription, "", harness.AgentLoginHome},
	} {
		a, err := s.Create(Fields{Mode: settings.ModeDirect, Name: "A" + string(rune('a'+i)), Harness: c.harness, Access: c.access, Home: c.home})
		if err != nil {
			t.Fatal(err)
		}
		if want := map[bool]string{true: HomePerson, false: HomeAgent}[c.home == HomePerson]; a.Home != want {
			t.Errorf("%s, home %q sent: home %q, want %q", c.harness, c.home, a.Home, want)
		}
		if a.Login != c.want {
			t.Errorf("%s on %s, home %q: login %q, want %q", c.harness, c.access, c.home, a.Login, c.want)
		}
		if got, _ := s.Get(a.ID); got.Login != c.want {
			t.Errorf("read back: login %q", got.Login)
		}
	}
}

// An edit that changes the harness or access of an agent with a login sets
// it again.
func TestEditSetsLoginAgain(t *testing.T) {
	s, _ := openAt(t, t.TempDir())
	a, err := s.Create(Fields{Mode: settings.ModeDirect, Name: "Own", Harness: Claude, Access: Subscription, Home: HomeAgent})
	if err != nil {
		t.Fatal(err)
	}
	if a, err = s.Update(a.ID, Fields{Name: "Own", Harness: Claude, Access: API}); err != nil || a.Login != harness.AgentLoginNone {
		t.Fatalf("to a key: %q %v", a.Login, err)
	}
	if a, err = s.Update(a.ID, Fields{Name: "Own", Harness: Codex, Access: Subscription}); err != nil || a.Login != harness.AgentLoginHome {
		t.Fatalf("to codex: %q %v", a.Login, err)
	}
}

// An agent saved before 0.7.8 has no login and never gains one: not by the
// upgrade (its stored row is read as it is), an edit, or a change of
// harness or access. Memory files are refused on it.
func TestAgentSavedBeforeNeverGainsALogin(t *testing.T) {
	dir := t.TempDir()
	_, db := openAt(t, dir)
	for _, old := range []map[string]any{
		{"id": "a_0000000000000001", "name": "Builder", "harness": Claude, "access": Subscription, "mode": "direct", "home": HomeAgent},
		{"id": "a_0000000000000002", "name": "Reviewer", "harness": Codex, "access": API, "mode": "direct", "home": HomeAgent},
		{"id": "a_0000000000000003", "name": "Mine", "harness": Claude, "access": Subscription, "mode": "direct", "home": HomePerson},
	} {
		old["owner"], old["created"], old["updated"] = testOwner, fixed(), fixed()
		data, _ := json.Marshal(old)
		if _, err := db.Queue.AddAgent(old["id"].(string), data, policy.Spec{}, agentrow.Change{Keys: []string{old["id"].(string)}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Open(db, testOwner, fixed)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range s.List() {
		if a.Login != "" {
			t.Fatalf("%s read with login %q", a.Name, a.Login)
		}
		for _, f := range []Fields{
			{Name: a.Name, Harness: a.Harness, Access: a.Access, Description: strp("edited")},
			{Name: a.Name, Harness: Codex, Access: Subscription},
			{Name: a.Name, Harness: Claude, Access: API},
			{Name: a.Name, Harness: Claude, Access: Subscription},
		} {
			got, err := s.Update(a.ID, f)
			if err != nil {
				t.Fatal(err)
			}
			if got.Login != "" {
				t.Errorf("%s gained login %q by %+v", a.Name, got.Login, f)
			}
		}
		_, err := s.Update(a.ID, Fields{Name: a.Name, Harness: Claude, Access: Subscription, Memory: map[string]string{"CLAUDE.md": "x"}})
		var bad *Invalid
		if !errors.As(err, &bad) || bad.Why != MemoryNeedsHome {
			t.Errorf("%s: memory on an agent saved before: %v", a.Name, err)
		}
	}
	// Read again from the store: still none.
	s2, err := Open(db, testOwner, fixed)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range s2.List() {
		if a.Login != "" || a.Memory != nil {
			t.Errorf("%s stored with login %q memory %v", a.Name, a.Login, a.Memory)
		}
	}
}

// Memory files: kept with the agent, replaced by an edit that sends them,
// kept by one that does not, cleared by {}; refused in the person's home and
// in a shape no home takes.
func TestAgentMemory(t *testing.T) {
	s, _ := openAt(t, t.TempDir())
	mem := map[string]string{"CLAUDE.md": "rules", "memory/MEMORY.md": "- a"}
	a, err := s.Create(Fields{Mode: settings.ModeDirect, Name: "Own", Harness: Claude, Access: Subscription, Home: HomeAgent, Memory: mem})
	if err != nil || !reflect.DeepEqual(a.Memory, mem) {
		t.Fatalf("created %v %v", a.Memory, err)
	}
	if a, _ = s.Update(a.ID, Fields{Name: "Own", Harness: Claude, Access: Subscription}); !reflect.DeepEqual(a.Memory, mem) {
		t.Errorf("an edit without memory changed it: %v", a.Memory)
	}
	if a, _ = s.Update(a.ID, Fields{Name: "Own", Harness: Claude, Access: Subscription, Memory: map[string]string{"CLAUDE.md": "v2"}}); a.Memory["CLAUDE.md"] != "v2" || len(a.Memory) != 1 {
		t.Errorf("replaced: %v", a.Memory)
	}
	if a, _ = s.Update(a.ID, Fields{Name: "Own", Harness: Claude, Access: Subscription, Memory: map[string]string{}}); a.Memory != nil {
		t.Errorf("cleared: %v", a.Memory)
	}
	var bad *Invalid
	if _, err := s.Create(Fields{Mode: settings.ModeDirect, Name: "Mine", Harness: Claude, Access: Subscription, Home: HomePerson, Memory: mem}); !errors.As(err, &bad) || bad.Why != MemoryNeedsHome {
		t.Errorf("memory in the person's home: %v", err)
	}
	if _, err := s.Create(Fields{Mode: settings.ModeDirect, Name: "Bad", Harness: Claude, Access: Subscription, Home: HomeAgent, Memory: map[string]string{".credentials.json": "x"}}); !errors.As(err, &bad) {
		t.Errorf("a login file's path as memory: %v", err)
	}
}
