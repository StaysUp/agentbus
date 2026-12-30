package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/harness"
)

// A command AgentBus runs for a turn never gets more than the turn may do
// (commandLimit), for every harness and both workspace kinds. Each review P1
// of 2026-11-27 is a case (codex in a copy, codex read-only in a direct
// folder). A Copy turn's wall is no limit: its command runs as a shell turn
// that is walled itself (api: shellTurn), and in the wall codex's own sandbox
// is off.
func TestCommandLimit(t *testing.T) {
	edit := harness.Writes{Edit: []string{"/w"}}
	cases := []struct {
		name string
		h    string
		t    harness.Turn
		want string // "" may run, else a word of the refusal
	}{
		{"claude direct, may edit", "claude", harness.Turn{Writes: edit}, ""},
		{"claude direct, no edit folder", "claude", harness.Turn{}, "runs read-only"},
		{"codex direct, may edit", "codex", harness.Turn{Writes: edit}, "own sandbox"},
		{"codex direct, read-only", "codex", harness.Turn{}, "runs read-only"},
		{"opencode direct, may edit", "opencode", harness.Turn{Writes: edit}, ""},
		{"opencode direct, no edit folder", "opencode", harness.Turn{}, "runs read-only"},
		{"agy direct, may edit", "agy", harness.Turn{Writes: edit}, ""},
	}
	// A new agent with no box: codex's sandbox is off, unless its folder is left
	// out of what it may edit.
	cases = append(cases, []struct {
		name string
		h    string
		t    harness.Turn
		want string
	}{
		{"codex direct, limits off", "codex", harness.Turn{Writes: edit, NoLimits: true}, ""},
		{"codex direct, limits off, read-only", "codex", harness.Turn{NoLimits: true}, "runs read-only"},
	}...)
	for _, h := range harness.All() {
		cases = append(cases, struct {
			name string
			h    string
			t    harness.Turn
			want string
		}{h.Info().Name + " copy", h.Info().Name, harness.Turn{Writes: edit, InWall: true}, ""})
	}
	for _, c := range cases {
		h, ok := harness.Get(c.h)
		if !ok {
			t.Fatalf("no harness %s", c.h)
		}
		got := commandLimit(h, c.t)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Whose turns run with their harness's own limits off with no box: an agent's made
// from 0.7.8 on with a home of its own (Request.AgentLogin), and no other's. A
// folder that holds AgentBus's data keeps them, and so does Claude Code on a runner
// that runs as root, which it refuses to start with them off.
func TestNoLimits(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	below := filepath.Join(repo, "sub")
	odd := filepath.Join(dir, "repo (copy)")
	for _, d := range []string{filepath.Join(repo, ".git"), below, odd} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	data := []string{filepath.Join(dir, "data", "policy.json")}
	for _, c := range []struct {
		name, h, login, folder string
		walled, root           bool
		off, edits             bool
	}{
		{"codex, new", "codex", "home", repo, false, false, true, true},
		{"codex, new, as root", "codex", "home", repo, false, true, true, true},
		{"codex, saved before", "codex", "", repo, false, false, false, true},
		{"codex, new, the folder holds the data folder", "codex", "home", dir, false, false, false, false},
		{"claude, new, on a key", "claude", "none", repo, false, false, true, true},
		{"claude, new, as root", "claude", "machine", repo, false, true, false, true},
		{"claude, new, the folder holds the data folder", "claude", "machine", dir, false, false, false, true},
		{"agy, new", "agy", "home", repo, false, false, true, true},
		{"agy, new, the folder holds the data folder", "agy", "home", dir, false, false, false, true},
		{"opencode, new", "opencode", "none", repo, false, false, true, true},
		{"opencode, new, below a repository's root", "opencode", "none", below, false, false, true, true},
		{"opencode, saved before, below a repository's root", "opencode", "", below, false, false, false, false},
		{"opencode, new, the folder holds the data folder", "opencode", "none", dir, false, false, false, false},
		// No rule names a path with them off, so none is too odd for one.
		{"claude, new, a folder no rule can hold", "claude", "machine", odd, false, false, true, true},
		{"claude, saved before, a folder no rule can hold", "claude", "", odd, false, false, false, false},
		{"agy, new, a folder no rule can hold", "agy", "home", odd, false, false, true, true},
		// In the wall the wall says it, and nothing here changes.
		{"opencode, new, in the wall, below a repository's root", "opencode", "none", below, true, false, false, false},
		{"codex, new, in the wall", "codex", "home", repo, true, false, false, true},
	} {
		h, _ := harness.Get(c.h)
		w, off, why := limitsFor(h, c.folder, data, c.login, c.walled, c.root)
		turn := harness.Turn{Writes: w, NoLimits: off}
		if off != c.off || (len(w.Edit) > 0) != c.edits || (why == "") != c.edits {
			t.Errorf("%s: limits off %v, edits %q (%s); want %v, %v", c.name, off, w.Edit, why, c.off, c.edits)
		}
		// Off is off: no file is kept from its edit tools, and no rule names one.
		if args := strings.Join(h.Args(turn), " "); c.off && (len(w.Protect) > 0 || strings.Contains(args, data[0]) || strings.Contains(args, "("+c.folder) || strings.Contains(args, "(/"+c.folder)) {
			t.Errorf("%s: protects %q, started with %s", c.name, w.Protect, args)
		}
		// What a command of it may do follows how it is started.
		if c.off && commandLimit(h, turn) != "" {
			t.Errorf("%s: %q", c.name, commandLimit(h, turn))
		}
	}
}
