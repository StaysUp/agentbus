package run

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/staysup/agentbus/harness"
)

// After a codex turn, the names its own models cache in the home the turn
// ran in lists are kept for the runner's report; a turn with no home to read,
// no cache, or a harness that keeps none, changes nothing.
func TestReadModels(t *testing.T) {
	home := t.TempDir()
	at := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	e := &Engine{cfg: Config{Now: func() time.Time { return at }}}
	codex, _ := harness.Get("codex")
	claude, _ := harness.Get("claude")
	dir := configDir(codex.Info(), []string{"HOME=" + home}, "")
	if dir != filepath.Join(home, ".codex") {
		t.Fatalf("codex's config folder %q", dir)
	}
	e.readModels("codex", dir)
	if len(e.Models()) != 0 {
		t.Fatal("models with no cache")
	}
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(`{"models":[{"slug":"gpt-6.1-sol","visibility":"list"},{"slug":"gpt-reserve","visibility":"hide"}]}`), 0o600)
	e.readModels("claude", configDir(claude.Info(), []string{"HOME=" + home}, ""))
	if len(e.Models()) != 0 {
		t.Fatal("claude keeps no cache")
	}
	e.readModels("codex", "")
	if len(e.Models()) != 0 {
		t.Fatal("a turn with no home to read was read")
	}
	e.readModels("codex", dir)
	got := e.Models()["codex"]
	if !slices.Equal(got.Names, []string{"gpt-6.1-sol"}) || !got.At.Equal(at) {
		t.Fatalf("%+v", got)
	}
	// The tool's own variable names its folder when set (CODEX_HOME).
	if d := configDir(codex.Info(), []string{"HOME=" + home, "CODEX_HOME=.codex"}, "/turn/folder"); d != "/turn/folder/.codex" {
		t.Errorf("a relative CODEX_HOME reads %q, want it under the turn's folder", d)
	}
	if d := configDir(codex.Info(), []string{"HOME=" + home, "CODEX_HOME=/elsewhere"}, "/turn/folder"); d != "/elsewhere" {
		t.Fatalf("CODEX_HOME not followed: %q", d)
	}
	if d := configDir(codex.Info(), nil, ""); d != "" {
		t.Fatalf("no home, yet a folder: %q", d)
	}
	// A cache that is a link out of the folder is not followed.
	os.Remove(filepath.Join(dir, "models_cache.json"))
	other := filepath.Join(t.TempDir(), "x.json")
	os.WriteFile(other, []byte(`{"models":[{"slug":"elsewhere"}]}`), 0o600)
	if err := os.Symlink(other, filepath.Join(dir, "models_cache.json")); err != nil {
		t.Fatal(err)
	}
	e.readModels("codex", dir)
	if got := e.Models()["codex"]; !slices.Equal(got.Names, []string{"gpt-6.1-sol"}) {
		t.Fatalf("followed a link out of the home: %+v", got)
	}
}

// The runner's probe reads each harness's models cache in the machine's own
// home, before any turn, for every harness that keeps one (#303: Codex's
// list was empty until Codex's first turn through AgentBus). A list read
// again unchanged keeps its time, so a probe does not change the report; a
// relative CODEX_HOME, which only a turn's folder resolves, is not read.
func TestReadOwnModels(t *testing.T) {
	home := t.TempDir()
	at := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	now := at
	e := &Engine{cfg: Config{Now: func() time.Time { return now }}}
	dir := filepath.Join(home, ".codex")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(`{"models":[{"slug":"gpt-6.1-sol","visibility":"list"}]}`), 0o600)
	e.ReadOwnModels([]string{"HOME=" + home, "CODEX_HOME=.codex"})
	if len(e.Models()) != 0 {
		t.Fatalf("a relative CODEX_HOME was read: %+v", e.Models())
	}
	e.ReadOwnModels([]string{"HOME=" + home})
	got := e.Models()
	if len(got) != 1 || !slices.Equal(got["codex"].Names, []string{"gpt-6.1-sol"}) || !got["codex"].At.Equal(at) {
		t.Fatalf("%+v", got)
	}
	now = at.Add(time.Minute)
	e.ReadOwnModels([]string{"HOME=" + home})
	if g := e.Models()["codex"]; !g.At.Equal(at) {
		t.Fatalf("the same list read again moved its time: %+v", g)
	}
	os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(`{"models":[{"slug":"gpt-6.2","visibility":"list"}]}`), 0o600)
	e.ReadOwnModels([]string{"HOME=" + home})
	if g := e.Models()["codex"]; !slices.Equal(g.Names, []string{"gpt-6.2"}) || !g.At.Equal(now) {
		t.Fatalf("a new list: %+v", g)
	}
}
