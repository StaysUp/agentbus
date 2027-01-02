//go:build integration

package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// An agent made from a package with files, across processes
// (control and a separate runner), sent no home: its home is its own, it is
// saved with login machine, and its first turn starts on a runner where its
// home holds no login. The turn runs in the agent's own home on the
// machine's login: the home's config folder, the login store variable set
// empty in the environment and never in --settings (where empty reads as
// unset), the credential variables pinned empty, only AgentBus's tools, and
// the files written into the home. Its home read not logged in by
// the runner stops none of its turns, and GET /api/v0/runners lists no
// login line for it.
func TestXProcPackageAgentOnTheMachinesLogin(t *testing.T) {
	t.Parallel()
	reg := t.TempDir()
	if err := os.MkdirAll(filepath.Join(reg, "agents"), 0o700); err != nil {
		t.Fatal(err)
	}
	pkg := `{"package": "mem_builder", "kind": "agent", "version": 1, "title": "Builder",
		"description": "Builds.",
		"spec": {"name": "Builder", "harness": "claude", "access": "subscription", "mode": "direct",
			"files": {"CLAUDE.md": "Run the tests before you finish.\n", "memory/MEMORY.md": "- notes go here\n"}}}`
	if err := os.WriteFile(filepath.Join(reg, "agents", "mem_builder.yaml"), []byte(pkg), 0o600); err != nil {
		t.Fatal(err)
	}
	g := newHomeLoginRig(t, "2000", "AGENTBUS_TEST_PACKAGES="+reg)

	code, raw := g.x.post("/api/v0/agents", map[string]any{"from": map[string]any{"package": "mem_builder"}})
	var made struct {
		ID, Home, Login string
		Files           []struct{ Path, Hash string }
	}
	if code != 201 || json.Unmarshal(raw, &made) != nil || made.ID == "" {
		t.Fatalf("made from the package: %d %.300s", code, raw)
	}
	if made.Home != "agent" || made.Login != "machine" || len(made.Files) != 2 || made.Files[0].Path != "CLAUDE.md" || made.Files[1].Path != "memory/MEMORY.md" {
		t.Fatalf("the agent made: %+v", made)
	}
	home := filepath.Join(g.root, "work", "homes", "agents", made.ID)
	conf := filepath.Join(home, ".claude")

	st, rep := g.turn(t, made.ID, "build it")
	if v, _ := envKV(rep.Env, "CLAUDE_CONFIG_DIR"); v != conf {
		t.Errorf("CLAUDE_CONFIG_DIR=%q, want %q", v, conf)
	}
	if v, ok := envKV(rep.Env, "CLAUDE_SECURESTORAGE_CONFIG_DIR"); !ok || v != "" {
		t.Errorf("CLAUDE_SECURESTORAGE_CONFIG_DIR=%q (set %v), want set and empty", v, ok)
	}
	for _, k := range xprocClaudeClear {
		if v, ok := envKV(rep.Env, k); ok {
			t.Errorf("the turn on the machine's login got %s=%q", k, v)
		}
	}
	i := slices.Index(rep.Args, "--settings")
	if i < 0 || i+1 >= len(rep.Args) {
		t.Fatalf("the turn has no --settings: %q", rep.Args)
	}
	var set struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(rep.Args[i+1]), &set); err != nil {
		t.Fatal(err)
	}
	if v, ok := set.Env["CLAUDE_SECURESTORAGE_CONFIG_DIR"]; !ok || v != "" {
		t.Errorf("--settings sets the login store to %q (set %v), want pinned empty, so no settings file moves it", v, ok)
	}
	for _, k := range xprocClaudeClear {
		if v, ok := set.Env[k]; !ok || v != "" {
			t.Errorf("--settings env %s=%q (set %v), want pinned empty", k, v, ok)
		}
	}
	if !slices.Contains(rep.Args, "--strict-mcp-config") {
		t.Errorf("the turn may load the folder's MCP servers: %q", rep.Args)
	}

	for name, want := range map[string]string{"CLAUDE.md": "Run the tests before you finish.\n", "memory/MEMORY.md": "- notes go here\n"} {
		if b, err := os.ReadFile(filepath.Join(conf, name)); err != nil || string(b) != want {
			t.Errorf("the file %s: %q %v", name, b, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(conf, ".credentials.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the agent's home holds a login: %v", err)
	}

	_, raw = g.x.get("/api/v0/sessions/" + st.Session + "/events")
	if !strings.Contains(string(raw), `"login":"machine"`) || !strings.Contains(string(raw), `"home_written":["CLAUDE.md","memory/MEMORY.md"]`) {
		t.Errorf("the turn's start does not say its login and the files written: %.2000s", raw)
	}

	// The runner reports the agent's home as not logged in (it holds no
	// login), and control still starts its turns: they never use one. A
	// codex agent's home, made after it, is reported by the same probe, so
	// once its row is on control the Builder's is too.
	coder := g.agent(t, "Coder", "codex", "agent")
	g.refused(t, coder, "make its home")
	g.waitHomeLogin(t, coder, "codex", "no")
	if row := g.homeLogin(t, made.ID, "claude"); row.Login != "" {
		t.Errorf("GET /api/v0/runners lists a login for an agent on the machine's: %+v", row)
	}
	g.turn(t, made.ID, "again")
}
