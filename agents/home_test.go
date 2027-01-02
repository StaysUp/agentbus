package agents

import (
	"errors"
	"testing"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/settings"
)

// An agent's home is its own unless its creator says person (from 0.7.8 on;
// person before), and survives a reopen (DESIGN_packages 16.4). A word that
// names no home is refused at a create and at an edit.
func TestHomeIsSetOnCreate(t *testing.T) {
	dir := t.TempDir()
	s, db := openAt(t, dir)
	own, err := s.Create(Fields{Name: "Reviewer", Harness: "claude", Access: Subscription, Mode: "direct", Home: HomeAgent})
	if err != nil || own.Home != HomeAgent {
		t.Fatalf("create home agent: %+v %v", own, err)
	}
	plain, err := s.Create(Fields{Name: "Plain", Harness: "claude", Access: Subscription, Mode: "direct"})
	if err != nil || plain.Home != HomeAgent {
		t.Fatalf("create with no home: %+v %v", plain, err)
	}
	mine, err := s.Create(Fields{Name: "Mine", Harness: "claude", Access: Subscription, Mode: "direct", Home: HomePerson})
	if err != nil || mine.Home != HomePerson {
		t.Fatalf("create home person: %+v %v", mine, err)
	}
	var inv *Invalid
	if _, err := s.Create(Fields{Name: "Odd", Harness: "claude", Access: Subscription, Mode: "direct", Home: "shared"}); !errors.As(err, &inv) || inv.Why != BadHome {
		t.Errorf("a home that names none: %v", err)
	}
	if _, err := s.Update(own.ID, Fields{Name: "Reviewer", Harness: "claude", Access: Subscription, Home: "shared"}); !errors.As(err, &inv) || inv.Why != BadHome {
		t.Errorf("an edit to a home that names none: %v", err)
	}
	// An update that leaves it out, or sends the same, keeps it.
	for _, h := range []string{"", HomeAgent} {
		got, err := s.Update(own.ID, Fields{Name: "Reviewer", Harness: "claude", Access: Subscription, Home: h})
		if err != nil || got.Home != HomeAgent || got.Login != harness.AgentLoginMachine {
			t.Errorf("update with home %q: %+v %v", h, got, err)
		}
	}
	db.Close()
	s, _ = openAt(t, dir)
	if got, _ := s.Get(own.ID); got.Home != HomeAgent {
		t.Errorf("after a reopen: home %q", got.Home)
	}
}

// An edit moves an agent's home either way: its id, key and creation stay, its
// login is set as a create sets it, and its files stay on home person, unused,
// so the way back finds them as they were. On home person no file can be
// written and one can be removed. The move is one change of the agent, at the
// version it names, and is read again from the row.
func TestAnEditMovesTheHome(t *testing.T) {
	dir := t.TempDir()
	s, db := openAt(t, dir)
	e := Editor{s: s}
	files := map[string]homefiles.File{"CLAUDE.md": homefiles.FileOf([]byte("rules")), "skills/review/run.sh": homefiles.FileOf([]byte("echo"))}
	a, err := s.Create(Fields{Mode: settings.ModeDirect, Name: "Own", Harness: Claude, Access: Subscription, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	var bad *Invalid
	if _, _, err := e.UpdateIf(a.ID, Fields{Name: "Own", Harness: Claude, Access: Subscription, Home: HomePerson}, agentrow.VersionOf(a.Version+1)); !errors.Is(err, agentrow.ErrChanged) {
		t.Fatalf("a move at another version: %v", err)
	}
	_, p, err := e.UpdateIf(a.ID, Fields{Name: "Own", Harness: Claude, Access: Subscription, Home: HomePerson}, a.Tag())
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != a.ID || p.KeyID != a.KeyID || !p.Created.Equal(a.Created) || p.Home != HomePerson || p.Login != "" || len(p.Files) != 2 || p.Version == a.Version {
		t.Fatalf("moved to person: %+v", p)
	}
	if _, err := e.SetFile(a.ID, "CLAUDE.md", homefiles.FileOf([]byte("new")), agentrow.Any); !errors.As(err, &bad) || bad.Why != FilesNeedHome {
		t.Errorf("a file written on home person: %v", err)
	}
	if _, err := e.RemoveFile(a.ID, "AGENTS.md", agentrow.Any); !errors.As(err, &bad) || bad.Why != FilesNeedHome {
		t.Errorf("a file it does not have removed on home person: %v", err)
	}
	// A tool that takes none of its kept files is refused as on home agent: agy
	// keeps its skills elsewhere.
	if _, err := s.Update(a.ID, Fields{Name: "Own", Harness: "agy", Access: Subscription}); !errors.As(err, &bad) || bad.Why != FilesOfAnother {
		t.Errorf("home person, to a tool that takes none of its files: %v", err)
	}
	if p, err = e.RemoveFile(a.ID, "skills/review/run.sh", agentrow.Any); err != nil || len(p.Files) != 1 {
		t.Errorf("a file it has removed on home person: %v %v", p.Files, err)
	}
	_, back, err := e.UpdateIf(a.ID, Fields{Name: "Own", Harness: Claude, Access: Subscription, Home: HomeAgent}, p.Tag())
	if err != nil {
		t.Fatal(err)
	}
	if back.ID != a.ID || back.KeyID != a.KeyID || back.Home != HomeAgent || back.Login != harness.AgentLoginMachine || back.Files["CLAUDE.md"] != files["CLAUDE.md"] || len(back.Files) != 1 {
		t.Fatalf("moved back: %+v", back)
	}
	// Each harness and access gets, on the way back, the login a create gives it.
	for _, c := range []struct{ harness, access, want string }{
		{Codex, Subscription, harness.AgentLoginHome}, {"agy", Subscription, harness.AgentLoginHome}, {Codex, API, harness.AgentLoginNone},
	} {
		b, err := s.Create(Fields{Mode: settings.ModeDirect, Name: "To " + c.harness + c.access, Harness: c.harness, Access: c.access, Home: HomePerson})
		if err != nil {
			t.Fatal(err)
		}
		if b, err = s.Update(b.ID, Fields{Name: b.Name, Harness: c.harness, Access: c.access, Home: HomeAgent}); err != nil || b.Login != c.want {
			t.Errorf("%s on %s to home agent: login %q %v, want %q", c.harness, c.access, b.Login, err, c.want)
		}
		if b, err = s.Update(b.ID, Fields{Name: b.Name, Harness: c.harness, Access: c.access, Home: HomePerson}); err != nil || b.Login != "" {
			t.Errorf("%s on %s back to home person: login %q %v", c.harness, c.access, b.Login, err)
		}
	}
	db.Close()
	s, _ = openAt(t, dir)
	if got, _ := s.Get(a.ID); got.Home != HomeAgent || got.Login != harness.AgentLoginMachine || len(got.Files) != 1 {
		t.Errorf("after a reopen: %+v", got)
	}
}

// The event of a move names the fields it changed, home and login, never a value.
func TestAMoveNamesHomeAndLogin(t *testing.T) {
	s, db := openAt(t, t.TempDir())
	a, err := s.Create(Fields{Mode: settings.ModeDirect, Name: "Own", Harness: Claude, Access: Subscription})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(a.ID, Fields{Name: "Own", Harness: Claude, Access: Subscription, Home: HomePerson}); err != nil {
		t.Fatal(err)
	}
	got := db.changes[len(db.changes)-1].Keys
	want := []string{string(a.ID) + ".home", string(a.ID) + ".login"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("the move's change names %v, want %v", got, want)
	}
}

// An edit at no version answers the agent it replaced, not the one its caller
// read: another edit had moved the home between, so this one moves it back, and
// the two answers say so.
func TestAnEditAnswersTheAgentItReplaced(t *testing.T) {
	s, _ := openAt(t, t.TempDir())
	e := Editor{s: s}
	read, err := s.Create(Fields{Mode: settings.ModeDirect, Name: "Two", Harness: Codex, Access: Subscription})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(read.ID, Fields{Name: "Three", Harness: Codex, Access: Subscription, Home: HomePerson}); err != nil {
		t.Fatal(err)
	}
	was, now, err := e.UpdateIf(read.ID, Fields{Name: read.Name, Harness: Codex, Access: Subscription, Home: read.Home}, agentrow.Any)
	if err != nil {
		t.Fatal(err)
	}
	if was.Home != HomePerson || was.Name != "Three" || now.Home != HomeAgent || now.Name != "Two" || now.Login != harness.AgentLoginHome {
		t.Errorf("replaced %q in home %q with %q in home %q, login %q", was.Name, was.Home, now.Name, now.Home, now.Login)
	}
}
