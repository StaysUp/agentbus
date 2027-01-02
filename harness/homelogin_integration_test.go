//go:build integration

package harness

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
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
	opencode, _ := Get("opencode")
	if got := ProbeHome(context.Background(), opencode.Info(), nil, env, signed); got != LoginUnknown {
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
	for name, sources := range map[string]map[string]string{"claude": claudeSources, "codex": codexSources, "agy": agySources} {
		h, _ := Get(name)
		info := h.Info()
		dir := t.TempDir()
		home := t.TempDir()
		dump, argv := filepath.Join(dir, "env"), filepath.Join(dir, "argv")
		tool := filepath.Join(dir, "tool")
		if err := os.WriteFile(tool, []byte("#!/bin/sh\nenv > "+dump+"\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > "+argv+"\necho 'Error: Please sign in' >&2\nexit 1\n"), 0o700); err != nil {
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

// Finding 6 (2026-12-22): the line the person runs and the probe start the
// tool the same way: for each harness, the line run by a shell and the
// probe, both with the same inherited environment, give the stand-in the
// same value (or none) of every variable either names, and the same
// arguments apart from the subcommand (Login, StatusArgs). So a sign-in
// keeps the login where the turns and the probe look.
func TestHomeLoginLineIsTheProbesCommand(t *testing.T) {
	for _, h := range registry {
		info := h.Info()
		if info.HomeLogin == nil {
			continue
		}
		dir, home := t.TempDir(), t.TempDir()
		tool := filepath.Join(dir, info.Name)
		script := "#!/bin/sh\nn=probe; [ -f " + filepath.Join(dir, "probe.env") + " ] && n=line\n" +
			"env > " + dir + "/$n.env\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > " + dir + "/$n.args\n" +
			"echo 'Error: Please sign in' >&2\nexit 1\n"
		if err := os.WriteFile(tool, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		base := []string{"PATH=" + dir + ":/bin:/usr/bin", "HOME=/person"}
		pins := HomeLoginPins(info, home)
		for k := range pins {
			if k != "HOME" && k != "PATH" {
				base = append(base, k+"=inherited")
			}
		}
		probeInfo := info
		probeInfo.Program = tool
		ProbeHome(context.Background(), probeInfo, nil, func() []string { return base }, home)
		line := HomeLoginLine(info, home, nil, "")
		cmd := exec.Command("/bin/sh", "-c", line)
		cmd.Env = base
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "Please sign in") {
			t.Fatalf("%s: the line did not run the stand-in: %v %s", info.Name, err, out)
		}
		read := func(name string) []string {
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatalf("%s: %v", info.Name, err)
			}
			return strings.Split(strings.TrimSpace(string(b)), "\n")
		}
		probeEnv, lineEnv := read("probe.env"), read("line.env")
		for _, kv := range base {
			k, _, _ := strings.Cut(kv, "=")
			pv, pok := envSetOf(probeEnv, k)
			lv, lok := envSetOf(lineEnv, k)
			if k != "PATH" && (pv != lv || pok != lok) {
				t.Errorf("%s: %s is %q (%v) for the probe, %q (%v) for the line", info.Name, k, pv, pok, lv, lok)
			}
		}
		pa, la := read("probe.args"), read("line.args")
		if len(info.HomeLogin.Login) == 0 && len(la) == 1 && la[0] == "" {
			la = nil
		}
		pa, la = pa[:len(pa)-len(info.StatusArgs)], la[:len(la)-len(info.HomeLogin.Login)]
		if !slices.Equal(pa, la) {
			t.Errorf("%s: the probe ran %q before its subcommand, the line %q", info.Name, pa, la)
		}
	}
}

// codex from npm is a script that starts node (#!/usr/bin/env node), and node may be
// in a folder only the runner's PATH has, as nvm's is: the login line works in a
// shell that finds neither.
func TestTheLoginLineFindsWhatTheToolStarts(t *testing.T) {
	bin, nodes := t.TempDir(), t.TempDir()
	for at, script := range map[string]string{
		filepath.Join(bin, "codex"):           "#!/usr/bin/env stand-in-node\n",
		filepath.Join(nodes, "stand-in-node"): "#!/bin/sh\necho started for $1\n",
	} {
		if err := os.WriteFile(at, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	h, _ := Get("codex")
	line := HomeLoginLine(h.Info(), t.TempDir(), func(name string) (string, error) { return filepath.Join(bin, name), nil }, bin+":"+nodes+":/usr/bin:/bin")
	cmd := exec.Command("/bin/sh", "-c", line)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/person"}
	if out, err := cmd.CombinedOutput(); err != nil || !strings.HasPrefix(string(out), "started for "+filepath.Join(bin, "codex")) {
		t.Fatalf("%s: %v %s", line, err, out)
	}
}
