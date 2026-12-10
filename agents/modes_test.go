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

// 0.6.15 step 0: a settings database of 0.6.14 holds agents with no mode,
// beside the defaults kept in code. The upgrade gives each its latest
// session's mode, and one with no session the default, and stores them: a
// reopen reads the same modes.
func TestGiveModesUpgradesAgentsOf0614(t *testing.T) {
	dir := t.TempDir()
	_, db := openAt(t, dir)
	old014(t, db, "a_direct", "Lead")
	old014(t, db, "a_idle", "Idle")
	s, _ := openAt(t, dir)
	for id, m := range modesOf(s) {
		if m != "" {
			t.Fatalf("the test needs agents with no mode before the upgrade; %s has %q", id, m)
		}
	}
	latest := map[ids.AgentID]string{"a_direct": settings.ModeDirect, Claude: settings.ModeSandbox}
	n, err := s.GiveModes(func() (map[ids.AgentID]string, error) { return latest, nil })
	if err != nil {
		t.Fatal(err)
	}
	want := map[ids.AgentID]string{"a_direct": settings.ModeDirect, Claude: settings.ModeSandbox,
		"a_idle": DefaultMode, Codex: DefaultMode, "agy": DefaultMode}
	if n != len(want) {
		t.Errorf("gave %d agents a mode, want %d", n, len(want))
	}
	for _, s := range []*Store{s, func() *Store { s, _ := openAt(t, dir); return s }()} {
		got := modesOf(s)
		for id, m := range want {
			if got[id] != m {
				t.Errorf("%s: mode %q, want %q", id, got[id], m)
			}
		}
	}
}

// The upgrade runs once. A second start gives nothing, whatever the record
// says then, and does not read it; a mode the person set since stays.
func TestGiveModesRunsOnce(t *testing.T) {
	dir := t.TempDir()
	_, db := openAt(t, dir)
	old014(t, db, "a_one", "One")
	s, db := openAt(t, dir)
	if _, err := s.GiveModes(func() (map[ids.AgentID]string, error) {
		return map[ids.AgentID]string{"a_one": settings.ModeDirect}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if given, err := db.AgentModesGiven(); err != nil || !given {
		t.Fatalf("the upgrade is not marked done: %v %v", given, err)
	}
	if _, err := s.Update("a_one", Fields{Name: "One", Harness: Claude, Access: Subscription, Mode: settings.ModeSandbox}); err != nil {
		t.Fatal(err)
	}
	s, _ = openAt(t, dir)
	read := false
	n, err := s.GiveModes(func() (map[ids.AgentID]string, error) {
		read = true
		return map[ids.AgentID]string{"a_one": settings.ModeCopy}, nil
	})
	if err != nil || n != 0 || read {
		t.Fatalf("a second run gave %d (%v), read the record %v; want nothing", n, err, read)
	}
	if got := modesOf(s)["a_one"]; got != settings.ModeSandbox {
		t.Errorf("a_one after a second run: %q, want the person's sandbox", got)
	}
}

// A record that cannot be read gives no agent a mode and marks nothing done,
// so the next start runs the upgrade again.
func TestGiveModesKeepsNothingOnAReadError(t *testing.T) {
	dir := t.TempDir()
	_, db := openAt(t, dir)
	old014(t, db, "a_one", "One")
	s, db := openAt(t, dir)
	if _, err := s.GiveModes(func() (map[ids.AgentID]string, error) { return nil, errors.New("unreadable") }); err == nil {
		t.Fatal("a record read error was not passed on")
	}
	if given, _ := db.AgentModesGiven(); given {
		t.Fatal("the upgrade was marked done after a read error")
	}
	if got := modesOf(s)["a_one"]; got != "" {
		t.Errorf("a_one got %q after a read error", got)
	}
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

// Two stores of one database open before the upgrade: once the first gives
// the modes, the second, upgrading later, reads them as stored rather than
// keeping agents with no mode (CodeRabbit, 2026-12-09).
func TestGiveModesSecondStoreReadsTheModes(t *testing.T) {
	dir := t.TempDir()
	_, db := openAt(t, dir)
	old014(t, db, "a_one", "One")
	first, _ := openAt(t, dir)
	second, _ := openAt(t, dir)
	if _, err := first.GiveModes(func() (map[ids.AgentID]string, error) {
		return map[ids.AgentID]string{"a_one": settings.ModeDirect}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := second.GiveModes(func() (map[ids.AgentID]string, error) {
		t.Fatal("the second store read the record after the upgrade ran")
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := modesOf(second)["a_one"]; got != settings.ModeDirect {
		t.Fatalf("the second store's a_one: %q, want direct", got)
	}
}

// A default agent with no stored row has no mode until GiveModes writes one,
// and one a later release adds never gets a row from it. Get and List answer
// it as DefaultMode, so its turns are never held to nothing.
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
