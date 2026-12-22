//go:build integration

package harness

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// ProbeHome runs the entry's status command with its Pin and the switch at
// the home, and reads yes only for a home that holds the stand-in's login:
// one agent's home signed in says nothing of another's, nor of the
// machine's own login (the switch the environment held).
func TestProbeHomeAsksTheHome(t *testing.T) {
	dir := t.TempDir()
	argv := filepath.Join(dir, "argv")
	tool := filepath.Join(dir, "tool")
	script := "#!/bin/sh\necho \"$@\" > " + argv + "\n[ -f \"$CODEX_HOME/auth.json\" ] && exit 0\nexit 1\n"
	if err := os.WriteFile(tool, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	codex, _ := Get("codex")
	info := codex.Info()
	info.Program = tool
	signed, other, machine := t.TempDir(), t.TempDir(), t.TempDir()
	for _, d := range []string{signed, machine} {
		if err := os.MkdirAll(filepath.Join(d, ".codex"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(signed, ".codex", "auth.json"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(machine, ".codex", "auth.json"), []byte("x"), 0o600)
	env := func() []string {
		return []string{"PATH=/bin:/usr/bin", "CODEX_HOME=" + filepath.Join(machine, ".codex")}
	}
	if got := ProbeHome(context.Background(), info, nil, env, signed); got != LoginYes {
		t.Errorf("a signed-in home reads %s", got)
	}
	if b, _ := os.ReadFile(argv); strings.TrimSpace(string(b)) != `-c cli_auth_credentials_store="file" login status` {
		t.Errorf("the status command ran as %q", b)
	}
	if got := ProbeHome(context.Background(), info, nil, env, other); got != LoginNo {
		t.Errorf("a home not signed in reads %s, though the machine is", got)
	}
	agy, _ := Get("agy")
	if got := ProbeHome(context.Background(), agy.Info(), nil, env, signed); got != LoginUnknown {
		t.Errorf("a harness with no home login reads %s", got)
	}
}

// Round 1, P1, and round 2, finding 1 (2026-12-21): the probe of a home
// runs with every credential source at the value AgentBus gives it,
// whatever the runner's environment held, and claude's probe carries the
// same pins in its --settings, since a token in the home's own
// settings.json reads signed in otherwise (measured live, claude 2.1.353).
// So a home reads signed in only on its own login.
func TestProbeHomeSeesOnlyThePins(t *testing.T) {
	for name, sources := range map[string]map[string]string{"claude": claudeSources, "codex": codexSources} {
		h, _ := Get(name)
		info := h.Info()
		dir := t.TempDir()
		home := t.TempDir()
		dump, argv := filepath.Join(dir, "env"), filepath.Join(dir, "argv")
		tool := filepath.Join(dir, "tool")
		if err := os.WriteFile(tool, []byte("#!/bin/sh\nenv > "+dump+"\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > "+argv+"\nexit 1\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		info.Program = tool
		env := []string{"PATH=/bin:/usr/bin"}
		for k := range sources {
			env = append(env, k+"=inherited")
		}
		if got := ProbeHome(context.Background(), info, nil, func() []string { return env }, home); got != LoginNo {
			t.Errorf("%s: probe read %s", name, got)
		}
		b, err := os.ReadFile(dump)
		if err != nil {
			t.Fatal(err)
		}
		got := strings.Split(strings.TrimSpace(string(b)), "\n")
		for k, v := range sources {
			v = strings.Replace(v, "/h", home, 1)
			gv, ok := envSetOf(got, k)
			switch {
			case v == "" && ok:
				t.Errorf("%s: the probe ran with %s=%q", name, k, gv)
			case v != "" && gv != v:
				t.Errorf("%s: the probe ran with %s=%q, want %q", name, k, gv, v)
			}
		}
		if name != "claude" {
			continue
		}
		a, err := os.ReadFile(argv)
		if err != nil {
			t.Fatal(err)
		}
		args := strings.Split(strings.TrimSpace(string(a)), "\n")
		i := slices.Index(args, "--settings")
		if i < 0 || i+1 >= len(args) {
			t.Fatalf("claude's probe has no --settings: %q", args)
		}
		var set struct {
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal([]byte(args[i+1]), &set); err != nil {
			t.Fatal(err)
		}
		for k, v := range sources {
			if gv, ok := set.Env[k]; !ok || gv != strings.Replace(v, "/h", home, 1) {
				t.Errorf("claude's probe --settings env %s=%q (set %v)", k, gv, ok)
			}
		}
	}
}
