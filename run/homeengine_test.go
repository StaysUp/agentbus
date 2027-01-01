package run

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// homeEngine is a runner with homes for the sessions that need one:
// personal is agentbus up's, and a compute runner's (personal false) makes a
// home for every turn on a key.
func homeEngine(t *testing.T, personal bool) (e *Engine, home, homes string) {
	t.Helper()
	home, data, copies := realTemp(t), realTemp(t), realTemp(t)
	t.Setenv("HOME", home)
	// A CLI's state is looked up here before HOME (CLAUDE_CONFIG_DIR, CODEX_HOME): the
	// person's own folders must never change a test (#408).
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	homes = filepath.Join(copies, ".homes")
	path := filepath.Join(t.TempDir(), settings.PolicyFile)
	writePerm(t, path, "")
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e, err = New(Config{TurnTempRoot: testTurnTempRoot(t), TurnTempOwner: "test", Store: st, BaseURL: "http://127.0.0.1:1", ToolsFiles: t.TempDir(), Settings: settings.NewFiles(filepath.Dir(path)),
		Personal: personal, Homes: homes, HomesMade: filepath.Join(data, "homes-made"),
		Wire: func(string, string, Access) (Launch, error) {
			return Launch{Path: "/bin/sh", Env: os.Environ()}, nil
		},
		Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.StopAll)
	return e, home, homes
}

func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func h(t *testing.T, name string) harness.Harness {
	t.Helper()
	x, ok := harness.Get(name)
	if !ok {
		t.Fatalf("no harness %s", name)
	}
	return x
}
