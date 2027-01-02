package agents

import (
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"testing"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/filestore"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/homefiles"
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
// harness or access. Files are refused on it.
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
		if _, err := db.Queue.AddAgent(old["id"].(string), data, policy.Spec{}, agentrow.Change{Keys: []string{old["id"].(string)}}); err != nil {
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
		_, err := Editor{s: s}.SetFile(a.ID, "CLAUDE.md", homefiles.FileOf([]byte("x")), agentrow.Any)
		var bad *Invalid
		if !errors.As(err, &bad) || bad.Why != FilesNeedHome {
			t.Errorf("%s: a file on an agent saved before: %v", a.Name, err)
		}
	}
	// Read again from the store: still none.
	s2, err := Open(db, testOwner, fixed)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range s2.List() {
		if a.Login != "" || a.Files != nil {
			t.Errorf("%s stored with login %q files %v", a.Name, a.Login, a.Files)
		}
	}
}

// An agent's files: a write and a removal are each one change of the agent, at
// the version they name; an edit of the agent keeps them; they are read again
// from the row. Refused in the person's home, at a path its tool does not take,
// and over each limit, and then nothing changes.
func TestAgentFiles(t *testing.T) {
	s, db := openAt(t, t.TempDir())
	e := Editor{s: s}
	file := func(text string) homefiles.File { return homefiles.FileOf([]byte(text)) }
	first := map[string]homefiles.File{"CLAUDE.md": file("rules")}
	a, err := s.Create(Fields{Mode: settings.ModeDirect, Name: "Own", Harness: Claude, Access: Subscription, Home: HomeAgent, Files: first})
	if err != nil || !reflect.DeepEqual(a.Files, first) {
		t.Fatalf("created %v %v", a.Files, err)
	}
	stale := a.Tag()
	if a, err = e.SetFile(a.ID, "skills/review/run.sh", file("go"), stale); err != nil || len(a.Files) != 2 || a.Tag() == stale {
		t.Fatalf("a file: %v %s %v", a.Files, a.Tag(), err)
	}
	for what, err := range map[string]error{
		"a write":   func() error { _, err := e.SetFile(a.ID, "x.md", file("x"), stale); return err }(),
		"its check": func() error { f := file("x"); return s.CheckFile(a.ID, "x.md", &f, stale) }(),
		"a removal": func() error { _, err := e.RemoveFile(a.ID, "CLAUDE.md", stale); return err }(),
	} {
		if !errors.Is(err, agentrow.ErrChanged) {
			t.Errorf("%s at an earlier version: %v", what, err)
		}
	}
	want := map[string]homefiles.File{"CLAUDE.md": file("rules"), "skills/review/run.sh": file("go")}
	if a, err = s.Update(a.ID, Fields{Name: "Own", Harness: Claude, Access: API}); err != nil || !reflect.DeepEqual(a.Files, want) {
		t.Errorf("an edit of the agent: %v %v", a.Files, err)
	}
	again, err := Open(db, testOwner, fixed)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := again.Get(a.ID); err != nil || !reflect.DeepEqual(b.Files, want) {
		t.Errorf("read again: %v %v", b.Files, err)
	}
	var bad *Invalid
	// agy keeps its skills elsewhere, so it takes no script at that path.
	if _, err := s.Update(a.ID, Fields{Name: "Own", Harness: "agy", Access: Subscription}); !errors.As(err, &bad) || bad.Why != FilesOfAnother {
		t.Errorf("to a tool that takes no file there: %v", err)
	}
	if a, err = e.RemoveFile(a.ID, "skills/review/run.sh", a.Tag()); err != nil || len(a.Files) != 1 {
		t.Errorf("removed: %v %v", a.Files, err)
	}
	if _, err := e.RemoveFile(a.ID, "skills/review/run.sh", agentrow.Any); !errors.Is(err, ErrNoFile) {
		t.Errorf("removed twice: %v", err)
	}
	if _, err := s.Create(Fields{Mode: settings.ModeDirect, Name: "Mine", Harness: Claude, Access: Subscription, Home: HomePerson, Files: first}); !errors.As(err, &bad) || bad.Why != FilesNeedHome {
		t.Errorf("files in the person's home: %v", err)
	}
	for _, p := range []string{".credentials.json", "settings.json", "../x.md", "config/skills/a/run.sh", "CLAUDE.MD.txt", "claude.md"} {
		f := file("x")
		if err := s.CheckFile(a.ID, p, &f, agentrow.Any); !errors.As(err, &bad) {
			t.Errorf("a file at %s: %v", p, err)
		}
	}
	full := map[string]homefiles.File{}
	for i := range homefiles.MaxFilesBytes / homefiles.MaxFileBytes {
		full[strconv.Itoa(i)+".md"] = homefiles.File{Hash: file("x").Hash, Size: homefiles.MaxFileBytes}
	}
	b, err := s.Create(Fields{Mode: settings.ModeDirect, Name: "Full", Harness: Claude, Access: Subscription, Files: full})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.SetFile(b.ID, "one-more.md", file("x"), agentrow.Any); !errors.As(err, &bad) || bad.Why != homefiles.AllTooBig {
		t.Errorf("over 16 MiB: %v", err)
	}
	if c, _ := s.Get(b.ID); c.Version != b.Version || len(c.Files) != len(full) {
		t.Errorf("a refused write changed the agent: %s, %d files", c.Tag(), len(c.Files))
	}
}

// One limit of a file's size holds in the store and for an agent.
func TestOneLimitOfAFile(t *testing.T) {
	if homefiles.MaxFileBytes != filestore.MaxSize {
		t.Errorf("an agent's file is at most %d bytes, the store's %d", homefiles.MaxFileBytes, filestore.MaxSize)
	}
}
