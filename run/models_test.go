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
	e.readModels("codex", cfgPlace{top: dir})
	if len(e.Models()) != 0 {
		t.Fatal("models with no cache")
	}
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(`{"models":[{"slug":"gpt-6.1-sol","visibility":"list"},{"slug":"gpt-reserve","visibility":"hide"}]}`), 0o600)
	e.readModels("claude", configPlace(claude.Info(), []string{"HOME=" + home}, ""))
	if len(e.Models()) != 0 {
		t.Fatal("claude keeps no cache")
	}
	e.readModels("codex", cfgPlace{})
	if len(e.Models()) != 0 {
		t.Fatal("a turn with no home to read was read")
	}
	e.readModels("codex", cfgPlace{top: dir})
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
	e.readModels("codex", cfgPlace{top: dir})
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

// The list of the runner's own home and a turn's are kept apart: a turn's
// read never replaces the probe's, and the next probe does not flip the
// report back, so the list does not depend on which read ran last. A turn's
// list shows only where the own home holds none (review of 0.6.14).
func TestOwnModelsNotReplacedByATurn(t *testing.T) {
	at := time.Date(2026, 12, 8, 3, 0, 0, 0, time.UTC)
	e := &Engine{cfg: Config{Now: func() time.Time { return at }}}
	write := func(home, slug string) string {
		dir := filepath.Join(home, ".codex")
		os.MkdirAll(dir, 0o700)
		os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(`{"models":[{"slug":"`+slug+`","visibility":"list"}]}`), 0o600)
		return dir
	}
	turnDir := write(t.TempDir(), "from-a-turn")
	e.readModels("codex", cfgPlace{top: turnDir})
	if got := e.Models()["codex"].Names; !slices.Equal(got, []string{"from-a-turn"}) {
		t.Fatalf("no own list yet: %v, want the turn's", got)
	}
	own := t.TempDir()
	write(own, "own-login")
	e.ReadOwnModels([]string{"HOME=" + own})
	e.readModels("codex", cfgPlace{top: turnDir})
	if got := e.Models()["codex"].Names; !slices.Equal(got, []string{"own-login"}) {
		t.Fatalf("after a turn: %v, want the own home's", got)
	}
	at = at.Add(time.Hour)
	e.ReadOwnModels([]string{"HOME=" + own})
	if got := e.Models()["codex"]; !slices.Equal(got.Names, []string{"own-login"}) || !got.At.Equal(at.Add(-time.Hour)) {
		t.Fatalf("a probe of an unchanged list: %+v, want it and its first time", got)
	}
	// The own home's cache removed: the turn's list shows again.
	os.Remove(filepath.Join(own, ".codex", "models_cache.json"))
	e.ReadOwnModels([]string{"HOME=" + own})
	if got := e.Models()["codex"].Names; !slices.Equal(got, []string{"from-a-turn"}) {
		t.Fatalf("own cache removed: %v, want the turn's", got)
	}
}

// A turn's config folder that a turn made a link out of its home is never
// read: the folder is looked up through a root on the home, whether HOME
// names it or the harness's own variable does, as a session's home sets it
// (CODEX_HOME=<home>/.codex, run/context.go).
func TestReadModelsStaysInTheHome(t *testing.T) {
	for name, env := range map[string]func(home string) []string{
		"HOME": func(home string) []string { return []string{"HOME=" + home} },
		"CODEX_HOME": func(home string) []string {
			return []string{"HOME=" + home, "CODEX_HOME=" + filepath.Join(home, ".codex")}
		},
	} {
		t.Run(name, func(t *testing.T) {
			home, out := t.TempDir(), t.TempDir()
			e := &Engine{cfg: Config{Now: time.Now}}
			codex, _ := harness.Get("codex")
			os.WriteFile(filepath.Join(out, "models_cache.json"), []byte(`{"models":[{"slug":"outside","visibility":"list"}]}`), 0o600)
			if err := os.Symlink(out, filepath.Join(home, ".codex")); err != nil {
				t.Fatal(err)
			}
			e.readModels("codex", configPlace(codex.Info(), env(home), ""))
			if len(e.Models()) != 0 {
				t.Fatalf("read through a link out of the home: %+v", e.Models())
			}
		})
	}
}
