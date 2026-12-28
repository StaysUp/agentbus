package run

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/staysup/agentbus/harness"
)

// Review round 5 (2026-12-21): the runner reads a borrowed-login turn's
// models cache from the turn's own login folder (newLoginFolder), which sits
// in the session's temp folder, where the turn writes. The turn replaces the
// cache, the config folder above it, its login folder, or the session's
// temp folder with a link out of its folders; the runner's read refuses
// each, and never shows the list the link leads to. Untouched, the read
// takes the turn's own list.
func TestBorrowedLoginModelsReadFollowsNoLinkOut(t *testing.T) {
	codex, _ := harness.Get("codex")
	info := codex.Info()
	write := func(dir, slug string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, info.ModelsCache), []byte(`{"models":[{"slug":"`+slug+`","visibility":"list"}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// replace swaps rel, in the login folder's session folder, for a link to
	// an outside copy of what was there, whose cache lists "outside".
	for _, c := range []struct {
		name    string
		replace func(base, sub string, f toolsFolder, outside string)
	}{
		{"untouched", nil},
		{"the cache", func(_, _ string, f toolsFolder, outside string) {
			write(outside, "outside")
			swap(t, filepath.Join(f.path(), ".codex", info.ModelsCache), filepath.Join(outside, info.ModelsCache))
		}},
		{"its config folder", func(_, _ string, f toolsFolder, outside string) {
			write(outside, "outside")
			swap(t, filepath.Join(f.path(), ".codex"), outside)
		}},
		{"the login folder", func(_, _ string, f toolsFolder, outside string) {
			write(filepath.Join(outside, ".codex"), "outside")
			swap(t, f.path(), outside)
		}},
		{"the session's temp folder", func(base, sub string, f toolsFolder, outside string) {
			write(filepath.Join(outside, f.name, ".codex"), "outside")
			swap(t, filepath.Join(base, sub), outside)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			real := personLogin(t)
			base, sub := t.TempDir(), "s0000001"
			f, err := newLoginFolder(toolsPlace{base: base, sub: sub}, real, info)
			if err != nil {
				t.Fatal(err)
			}
			write(filepath.Join(f.path(), ".codex"), "turn")
			if c.replace != nil {
				c.replace(base, sub, f, t.TempDir())
			}
			e := &Engine{cfg: Config{Now: func() time.Time { return time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC) }}}
			e.readModels("codex", f.place(info.ConfigDir))
			got := e.Models()["codex"].Names
			switch {
			case slices.Contains(got, "outside"):
				t.Fatalf("the read followed a link out of the turn's folder: %v", got)
			case c.replace == nil && !slices.Equal(got, []string{"turn"}):
				t.Fatalf("an untouched folder: %v, want the turn's list", got)
			}
		})
	}
}

// swap replaces path with a link to to.
func swap(t *testing.T, path, to string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(to, path); err != nil {
		t.Fatal(err)
	}
}
