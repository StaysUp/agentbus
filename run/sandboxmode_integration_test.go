//go:build integration

package run

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// A Sandbox turn runs in a wall of the sandbox level, as its turn.started
// records, and under the person's permission rules: the gateway guards it by
// their forbid and ask lists, and its rules version is theirs. A Copy turn
// and a Direct turn in the same engine have neither: no rules, and the
// no-rules version. The Direct turn has no wall.
func TestSandboxTurnKeepsTheRules(t *testing.T) {
	t.Setenv("HOME", realDir(t))
	path := filepath.Join(t.TempDir(), settings.PolicyFile)
	writePerm(t, path, "forbid = [\"git push\"]\nask = [\"rm\"]\n")
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	var levels []string
	files := settings.NewFiles(filepath.Dir(path))
	e, err := New(Config{TurnTempRoot: testTurnTempRoot(t), TurnTempOwner: "test", Store: st, BaseURL: "http://127.0.0.1:1", ToolsFiles: t.TempDir(), Settings: files,
		Wire: func(string, string, Access) (Launch, error) {
			return Launch{Path: "/bin/sh", Args: []string{"-c", `while [ ! -f go ]; do sleep 0.05; done`}}, nil
		},
		Wall: func(w Wall, argv []string) ([]string, string, error) {
			levels = append(levels, w.Level)
			return argv, "s", os.Mkdir(w.Dir, 0o700)
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.StopAll(); st.Close() })
	person, _, err := files.Policy()
	if err != nil {
		t.Fatal(err)
	}
	_, copyVersion := settings.NoRules(person)
	copyRules := string(copyVersion)
	for _, c := range []struct {
		name    string
		sandbox bool
		level   string
		guarded bool
		copy    bool
	}{{"sandbox", true, WallSandbox, true, true}, {"copy", false, WallCopy, true, true}, {"direct", false, "", true, false}} {
		folder := realDir(t)
		turn, err := e.Start(Request{Harness: "claude", Folder: folder, Copy: c.copy, Temp: realDir(t), Sandbox: c.sandbox, Prompt: "hi"})
		if err != nil {
			t.Fatalf("%s: Start: %v", c.name, err)
		}
		forbid := e.Forbid(turn.Session, turn.ID)
		holds := e.Unlisted(turn.Session, turn.ID) == gateway.Ask
		ask := e.Ask(turn.Session, turn.ID)
		os.WriteFile(filepath.Join(folder, "go"), nil, 0o600)
		<-turn.Done()
		if guarded := len(forbid) > 0; guarded != c.guarded {
			t.Errorf("%s: forbid %q, want guarded %v", c.name, forbid, c.guarded)
		}
		// Only a Sandbox turn holds a command on no list for a person.
		if holds != c.sandbox {
			t.Errorf("%s: holds the unlisted: %v, want %v", c.name, holds, c.sandbox)
		}
		// The ask list is Sandbox's only; a forbid holds in every mode.
		if (len(ask) > 0) != c.sandbox {
			t.Errorf("%s: ask %q, want the person's in Sandbox only", c.name, ask)
		}
		if c.guarded && strings.Join(forbid, ",") != "git push" {
			t.Errorf("%s: forbid %q, want the person's", c.name, forbid)
		}
		ts := turnStarted(t, st, turn.ID)
		if c.level == "" && (ts.Wall == nil || ts.Wall.Level != WallDirect || ts.Wall.Engine != "") {
			t.Errorf("%s: turn.started wall %+v, want level direct alone", c.name, ts.Wall)
		}
		if c.level != "" && (ts.Wall == nil || ts.Wall.Level != c.level || ts.Wall.Engine != WallEngine) {
			t.Errorf("%s: turn.started wall %+v, want level %s", c.name, ts.Wall, c.level)
		}
		if isCopy := ts.RulesVersion == copyRules; isCopy == c.sandbox || ts.RulesVersion == "" {
			t.Errorf("%s: rules version %q, the Copy rules are %q", c.name, ts.RulesVersion, copyRules)
		}
	}
	if strings.Join(levels, ",") != WallSandbox+","+WallCopy { // none for Direct
		t.Errorf("the walls built: %q", levels)
	}
}

// Sandbox with no copy is not a mode: a Direct turn that names it runs as a
// Direct turn, with no wall.
func TestSandboxNeedsACopy(t *testing.T) {
	t.Setenv("HOME", realDir(t))
	e, st := wallEngine(t, `: > ran`, func(Wall, []string) ([]string, string, error) {
		return nil, "", errors.New("no wall is built for a Direct turn")
	})
	turn, err := e.Start(Request{Harness: "claude", Folder: realDir(t), Sandbox: true, Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	<-turn.Done()
	if ts := turnStarted(t, st, turn.ID); ts.Wall == nil || ts.Wall.Level != WallDirect || ts.Wall.Engine != "" {
		t.Errorf("a Direct turn recorded wall %+v, want level direct alone", ts.Wall)
	}
}

// A runner whose engine cannot build a wall refuses a Sandbox turn before
// anything starts, as it refuses a Copy turn.
func TestSandboxTurnWithoutWallRefused(t *testing.T) {
	t.Setenv("HOME", realDir(t))
	for _, build := range []func(Wall, []string) ([]string, string, error){
		nil,
		func(Wall, []string) ([]string, string, error) { return nil, "", errors.New("srt is not installed") },
	} {
		e, _ := wallEngine(t, `: > ran`, build)
		folder := realDir(t)
		_, err := e.Start(Request{Harness: "claude", Folder: folder, Copy: true, Temp: realDir(t), Sandbox: true, Prompt: "hi"})
		var r *Refusal
		if !errors.As(err, &r) || r.Status != http.StatusServiceUnavailable || !strings.Contains(r.Msg, noWall) {
			t.Fatalf("a Sandbox turn with no wall: %v, want 503 with %q", err, noWall)
		}
		if _, err := os.Stat(filepath.Join(folder, "ran")); !os.IsNotExist(err) {
			t.Fatal("the agent ran without the wall")
		}
	}
}
