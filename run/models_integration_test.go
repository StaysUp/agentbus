//go:build integration

package run

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// A turn's relative CODEX_HOME is the tool's, under the turn's folder where
// the tool runs: the models it left there are read after the turn (Codex
// t_479126e70124adcb P2; CodeRabbit: the fix read cmd.Dir before it was set).
func TestModelsFromARelativeCodexHome(t *testing.T) {
	folder := t.TempDir()
	if err := os.MkdirAll(filepath.Join(folder, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, ".codex", "models_cache.json"), []byte(`{"models":[{"slug":"gpt-in-the-folder","visibility":"list"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), settings.PolicyFile)
	writePerm(t, path, "")
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e, err := New(Config{TurnTempRoot: testTurnTempRoot(t), TurnTempOwner: "test", Store: st, BaseURL: "http://127.0.0.1:1", ToolsFiles: t.TempDir(), Settings: settings.NewFiles(filepath.Dir(path)),
		Wire: func(string, string, Access) (Launch, error) {
			return Launch{Path: "/usr/bin/true", Env: append(os.Environ(), "CODEX_HOME=.codex")}, nil
		},
		Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.StopAll)
	turn, err := e.Start(Request{Harness: "codex", Folder: folder, Prompt: "hi", OwnLogin: true, Token: "abt_turn", APIURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	<-turn.Done()
	if got := e.Models()["codex"].Names; !slices.Equal(got, []string{"gpt-in-the-folder"}) {
		t.Fatalf("models after the turn: %v, want the cache under the turn's folder", got)
	}
}
