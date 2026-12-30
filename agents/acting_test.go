package agents

import (
	"encoding/json"
	"testing"

	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// An agent made, changed and removed through As names its caller on each
// change, so the record says who did it, and its key is made by the caller's.
func TestEditorNamesItsCaller(t *testing.T) {
	s, db := openAt(t, t.TempDir())
	k, err := db.CreateKey(queue.DefaultTeam, "deploy", policy.Spec{}, nil, "h-deploy", fixed())
	if err != nil {
		t.Fatal(err)
	}
	by := json.RawMessage(`{"kind":"person","key_id":"` + k.ID + `","key_name":"deploy"}`)
	asker := queue.PersonBy(queue.Cause{}, k.ID, "", "")
	ed := s.As(asker, by)
	a, err := ed.Create(Fields{Name: "builder", Harness: Claude, Access: "subscription", Mode: "direct"})
	if err != nil {
		t.Fatal(err)
	}
	made := false
	ks, err := db.Keys(queue.DefaultTeam)
	for _, got := range ks {
		made = made || got.ID == a.KeyID && got.Agent == a.ID && got.MadeBy == k.ID
	}
	if err != nil || !made {
		t.Errorf("the agent's key %s is not one made by %s: %+v %v", a.KeyID, k.ID, ks, err)
	}
	if _, err := ed.Update(a.ID, Fields{Name: "builder two", Harness: Claude, Access: "subscription", Mode: "direct"}); err != nil {
		t.Fatal(err)
	}
	if err := ed.Remove(a.ID); err != nil {
		t.Fatal(err)
	}
	if len(db.changes) != 3 {
		t.Fatalf("changes: %d", len(db.changes))
	}
	for _, c := range db.changes {
		if string(c.By) != string(by) || c.Asker != asker {
			t.Errorf("change %v by %s (%v), want %s", c.Keys, c.By, c.Asker, by)
		}
	}
}

// A new agent's box is said by its key as it is saved: a line put on the key above it
// while the agent is on its way holds for it, and it is kept as it was answered.
func TestANewAgentsBoxIsItsKeysAsItIsSaved(t *testing.T) {
	dir := t.TempDir()
	s, db := openAt(t, dir)
	k, err := db.CreateKey(queue.DefaultTeam, "deploy", policy.Spec{}, nil, "h-deploy", fixed())
	if err != nil {
		t.Fatal(err)
	}
	ed := s.As(queue.PersonBy(queue.Cause{}, k.ID, "", ""), json.RawMessage(`{"kind":"person"}`))
	box := func(chain []policy.Link) string {
		if policy.Decide(chain, policy.BoxAsk()).Allow {
			return policy.BoxNone
		}
		return ""
	}
	make := func(name string, lines policy.Spec) Agent {
		t.Helper()
		a, err := ed.CreateFrom(Fields{Name: name, Harness: Claude, Access: Subscription, Mode: "direct"}, nil, lines, box)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	forbid := policy.Spec{Forbid: []policy.Rule{{Action: "box"}}}
	free, own := make("free", policy.Spec{}), make("own", forbid)
	db.before = func() {
		db.before = nil
		if _, err := db.UpdateKey(queue.DefaultTeam, k.ID, nil, 1, forbid, nil, fixed()); err != nil {
			t.Fatal(err)
		}
	}
	late := make("late", policy.Spec{})
	again, _ := openAt(t, dir)
	for _, c := range []struct {
		a    Agent
		want string
	}{{free, policy.BoxNone}, {own, ""}, {late, ""}} {
		kept, err := again.Get(c.a.ID)
		if err != nil || c.a.Box != c.want || kept.Box != c.want {
			t.Errorf("%s: answered box %q, kept %q, %v; want %q", c.a.Name, c.a.Box, kept.Box, err, c.want)
		}
	}
}
