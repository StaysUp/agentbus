//go:build integration

package main

// The step of 0.8.3 across processes, on a data folder agentbus 0.8.2 wrote
// (tools/upgrade083/testdata): control does not start on agents whose texts are in
// their rows, and writes nothing; upgrade083 makes files of them; then control
// starts, and a turn finds them in a new home.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// key082 is the made-up first key of that folder (testdata/makefixture.sh).
const key082 = "abp_0000000000000000000000000000000000000000000000000000000000000083"

// unpack082 puts that folder's files in home.
func unpack082(t *testing.T, home string) {
	t.Helper()
	tarball := filepath.Join("..", "..", "tools", "upgrade083", "testdata", "v082.tar.gz")
	if out, err := exec.Command("tar", "-C", home, "-xzf", tarball).CombinedOutput(); err != nil {
		t.Fatalf("unpack: %v %s", err, out)
	}
}

func TestXProcAgentTextsOf082(t *testing.T) {
	t.Parallel()
	tool := filepath.Join(t.TempDir(), "upgrade083")
	if out, err := exec.Command("go", "build", "-o", tool, "../../tools/upgrade083").CombinedOutput(); err != nil {
		t.Fatalf("build the program: %v\n%s", err, out)
	}
	x := startServer(t)
	x.setAgentEnv("ABTEST_FAKE_STDOUT=done")
	x.whileStopped(func() {
		for _, name := range []string{"events.db", "events.db-wal", "events.db-shm", "jobs.db", "jobs.db-wal", "jobs.db-shm", "settings.db", "settings.db-wal", "settings.db-shm"} {
			if err := os.Remove(filepath.Join(x.serverHome, name)); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
		unpack082(t, x.serverHome)
		runner := t.TempDir()
		for _, mode := range []string{"up", "server"} {
			before := bytesBelow(t, x.serverHome)
			cmd := exec.Command(x.bin, mode, "-listen", "127.0.0.1:0")
			cmd.Env = append(ownEnv(t).Environ(), "AGENTBUS_HOME="+x.serverHome, runnerFolderEnv(runner))
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), x.serverHome) || strings.Count(strings.TrimSpace(string(out)), "\n") != 0 ||
				!strings.Contains(string(out), "stop agentbus, run upgrade083, which comes with this release (upgrade083 ") || !strings.Contains(string(out), ", then start again") {
				t.Errorf("%s: %v %q, want one sentence that names the program", mode, err, out)
			}
			sameBytes(t, mode, bytesBelow(t, x.serverHome), before)
			if made := bytesBelow(t, runner); len(made) != 1 {
				t.Errorf("%s wrote in the runner's folder: %d entries", mode, len(made))
			}
		}
		if out, err := exec.Command(tool, x.serverHome).CombinedOutput(); err != nil {
			t.Fatalf("upgrade083: %v\n%s", err, out)
		}
	})
	x.tok = key082
	byName := map[string]agentRow083{}
	code, raw := x.get("/api/v0/agents")
	var list struct{ Agents []agentRow083 }
	if code != 200 || json.Unmarshal(raw, &list) != nil || len(list.Agents) != 3 {
		t.Fatalf("the agents: %d %s", code, raw)
	}
	for _, a := range list.Agents {
		byName[a.Name] = a
	}
	builder := byName["Builder"].ID
	// The record has the change, made by nobody it can name.
	heard := x.follow()
	waitFor(t, "the record to have the change", func() bool {
		return slices.ContainsFunc(heard(), func(ev event.Event) bool {
			return ev.Kind == event.SettingsChanged && slices.Equal(ev.Keys, []string{builder + ".files"}) && ev.By == nil
		})
	})
	// An edit of the agent keeps them: what its row held before was lost at one.
	if code, raw := x.do("PUT", "/api/v0/agents/"+builder, map[string]any{"name": "Builder", "harness": "claude", "access": "subscription", "model": "opus"}); code != 200 {
		t.Fatalf("an edit: %d %s", code, raw)
	}
	x.addRunner("far", realTemp(t))
	x.waitFolders(1)
	run := x.runAgent(builder, x.folders()[0])
	if want := "CLAUDE.md memory/notes.md"; strings.Join(run.HomeWritten, " ") != want {
		t.Errorf("the turn wrote %q, want %s", run.HomeWritten, want)
	}
	home := filepath.Join(x.runnerHomes["far"], "work", "homes", "agents", builder, ".claude")
	for p, want := range map[string]string{"CLAUDE.md": "Run the tests.\n", "memory/notes.md": "Ünicode <notes>.\n"} {
		if b, err := os.ReadFile(filepath.Join(home, p)); err != nil || string(b) != want {
			t.Errorf("%s in the new home: %q, %v", p, b, err)
		}
	}
}

// agentRow083 is an agent as its list names it.
type agentRow083 struct{ ID, Name string }

// A folder whose only texts are a removed agent's, or that has none, needs no step.
func TestAFolderWithNoTextsNeedsNoStep(t *testing.T) {
	t.Parallel()
	home := filepath.Join(t.TempDir(), "agent$cash")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := agentTextsMoved(home); err != nil {
		t.Fatalf("a new folder: %v", err)
	}
	unpack082(t, home)
	if err := agentTextsMoved(home); err == nil || !strings.Contains(err.Error(), "(upgrade083 '"+home+"')") {
		t.Fatalf("a folder with texts: %v, want the command that upgrades it", err)
	}
	db, err := queue.OpenFile(filepath.Join(home, "jobs.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE agents SET data = json_remove(data, '$.memory') WHERE state = ''`); err != nil {
		t.Fatal(err)
	}
	if err := agentTextsMoved(home); err != nil {
		t.Errorf("only a removed agent has texts: %v", err)
	}
}
