package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// Findings 1 and 4 (2026-12-22): the probe of an agy home made before agy
// kept a login of its own, which holds links to the person's login (the
// login file, the 1.6.1 marker, Library/Keychains), removes them first
// and reads the home signed out, with its line, without starting agy: the
// home holds no login file of its own. The person's files stay as they
// were.
func TestProbeOfAnAgyHomeWithThePersonsLinks(t *testing.T) {
	data := t.TempDir()
	st, err := store.Open(filepath.Join(data, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	homes := run.AgentHomes{Dir: filepath.Join(data, "agents"), Made: filepath.Join(data, "made")}
	eng, err := run.New(run.Config{Store: st, BaseURL: "http://127.0.0.1:1", ToolsFiles: t.TempDir(), AgentHomes: homes.Dir, HomesMade: homes.Made})
	if err != nil {
		t.Fatal(err)
	}
	const agent = ids.AgentID("a_0123456789abcdef")
	home, why := homes.Make(agent)
	if why != "" {
		t.Fatal(why)
	}
	real := t.TempDir()
	agy, _ := harness.Get("agy")
	links := append(slices.Clone(agy.Info().HomeLinks), "Library/Keychains")
	for _, l := range links {
		for _, p := range []string{filepath.Join(real, l), filepath.Join(home, l)} {
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(real, l), []byte("PERSON"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(real, l), filepath.Join(home, l)); err != nil {
			t.Fatal(err)
		}
	}
	ran := false
	r := &Runner{cfg: Config{Engine: eng, LookPath: func(string) (string, error) { ran = true; return "", errors.New("not here") }}}
	rows := r.probeHomes(context.Background())
	if len(rows) != 1 || rows[0].Harness != "agy" || rows[0].Login != harness.LoginNo || rows[0].Line != harness.HomeLoginLine(agy.Info(), home) {
		t.Fatalf("rows %+v, want agy read no with its line", rows)
	}
	if ran {
		t.Error("the probe looked for agy, though the home holds no login of its own")
	}
	for _, l := range links {
		if _, err := os.Lstat(filepath.Join(home, l)); err == nil {
			t.Errorf("%s is still in the home", l)
		}
		if b, err := os.ReadFile(filepath.Join(real, l)); err != nil || string(b) != "PERSON" {
			t.Errorf("the person's %s: %q %v", l, b, err)
		}
	}
}
