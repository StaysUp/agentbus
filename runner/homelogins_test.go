package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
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
	tool := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\n: > \"$0.ran\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	found := func(string) (string, error) { return tool, nil }
	r := &Runner{cfg: Config{Engine: eng, LookPath: found}}
	rows := r.probeHomes(context.Background())
	if len(rows) != 1 || rows[0].Harness != "agy" || rows[0].Login != harness.LoginNo || !strings.HasSuffix(rows[0].Line, " "+tool) {
		t.Fatalf("rows %+v, want agy read no with its line", rows)
	}
	if _, err := os.Stat(tool + ".ran"); err == nil {
		t.Error("the probe started agy, though the home holds no login of its own")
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

// A person who logs in while the tool is asked has a login the answer does not know.
// Control refuses a turn on a login that was there and ended, so the row must not read
// as one: it reads no login, and the next probe reads the new one.
func TestALoginMadeDuringAProbeIsNotOneThatEnded(t *testing.T) {
	r, root := storageRunner(t)
	tool := filepath.Join(t.TempDir(), "codex")
	script := `#!/bin/sh
test -f "$CODEX_HOME/auth.json" && exit 0
echo '{"tokens":{}}' > "$CODEX_HOME/auth.json"
exit 1
`
	if err := os.WriteFile(tool, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	r.cfg.LookPath = func(name string) (string, error) {
		if name == "codex" {
			return tool, nil
		}
		return "", errors.New("not here")
	}
	const agent = "a_1111111111111111"
	r.wantHomes(1, []queue.WantedHome{{Agent: agent, Harness: "codex"}})
	r.makeHomes()
	rows := r.probeHomes(context.Background())
	if !isThere(filepath.Join(root, "work", "homes", "agents", agent, ".codex", "auth.json")) {
		t.Fatal("the stand-in made no login while it was asked")
	}
	if len(rows) != 1 || rows[0].Login != harness.LoginNo || rows[0].Own {
		t.Fatalf("rows %+v, want no login, and none of its own that ended", rows)
	}
	if rows = r.probeHomes(context.Background()); len(rows) != 1 || rows[0].Login != harness.LoginYes || !rows[0].Own {
		t.Fatalf("rows %+v, want the new login", rows)
	}
}

// A wanted home is made where its tool is installed, also when that is installed
// later, and never for an agent whose removal already ran here, though a list from
// before it still names the agent. No more are made than a report can carry.
func TestWantedHomesAreMade(t *testing.T) {
	r, root := storageRunner(t)
	here := map[string]bool{"codex": true}
	r.cfg.LookPath = func(name string) (string, error) {
		if here[name] {
			return "/bin/" + name, nil
		}
		return "", errors.New("not here")
	}
	const coder, agy = "a_1111111111111111", "a_2222222222222222"
	there := func(agent string) bool { return isThere(filepath.Join(root, "work", "homes", "agents", agent)) }
	wanted := []queue.WantedHome{{Agent: coder, Harness: "codex"}, {Agent: agy, Harness: "agy"}, {Agent: "a_3", Harness: "later-tool"}}
	r.wantHomes(1, wanted)
	r.makeHomes()
	if !there(coder) || !isThere(filepath.Join(root, "work", "homes", "agents", coder, ".codex")) || there(agy) || there("a_3") {
		t.Fatalf("codex home %v, agy home %v: want the installed tool's alone", there(coder), there(agy))
	}
	here["agy"] = true
	r.makeHomes()
	if !there(agy) {
		t.Error("a tool installed later got no home")
	}

	// An agent moved to another tool gets that tool's folder in the home it has.
	moved := filepath.Join(root, "work", "homes", "agents", coder)
	if err := os.WriteFile(filepath.Join(moved, ".codex", "kept"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, _ := harness.Get("agy")
	r.wantHomes(1, []queue.WantedHome{{Agent: coder, Harness: "agy"}})
	r.makeHomes()
	if !isThere(filepath.Join(moved, info.Info().ConfigDir)) || !isThere(filepath.Join(moved, ".codex", "kept")) {
		t.Error("an agent moved to agy has no folder of agy, or lost what its home held")
	}

	if f, _ := r.removeWork(context.Background(), tried(r, removeJob(9, queue.Removal{Agent: coder}))); f.Status != queue.Finished || there(coder) {
		t.Fatalf("the removal ended %+v", f)
	}
	r.wantHomes(1, wanted)
	r.makeHomes()
	if there(coder) {
		t.Error("a list from before the removal made the home again")
	}

	var many []queue.WantedHome
	for i := range queue.MaxHomeLogins + 5 {
		many = append(many, queue.WantedHome{Agent: ids.AgentID(fmt.Sprintf("a_%016d", i)), Harness: "codex"})
	}
	r.wantHomes(2, many)
	r.makeHomes()
	if made, err := os.ReadDir(filepath.Join(root, "work", "homes", "agents")); err != nil || len(made) != queue.MaxHomeLogins {
		t.Errorf("%d homes (%v), want %d", len(made), err, queue.MaxHomeLogins)
	}
}
