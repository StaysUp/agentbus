package harness

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// envMap is env as a map, and whether each name is present.
func envMap(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

func mustInfo(t *testing.T, name string) Info {
	t.Helper()
	h, ok := Get(name)
	if !ok {
		t.Fatalf("no harness %s", name)
	}
	return h.Info()
}

func TestAgentLoginOf(t *testing.T) {
	for _, c := range []struct{ harness, access, want string }{
		{"claude", Subscription, AgentLoginMachine},
		{"claude", "", AgentLoginMachine},
		{"claude", API, AgentLoginNone},
		{"claude", OpenRouter, AgentLoginNone},
		{"codex", Subscription, AgentLoginHome},
		{"agy", Subscription, AgentLoginHome},
		{"codex", API, AgentLoginNone},
		{"opencode", OpenRouter, AgentLoginNone},
	} {
		if got := AgentLoginOf(mustInfo(t, c.harness), c.access); got != c.want {
			t.Errorf("%s on %s: login %q, want %q", c.harness, c.access, got, c.want)
		}
	}
}

// TestMachineLoginEnv: a claude turn on the machine's login, its config in
// the agent's home, has the store variable set and empty (the machine's
// default login), its config folder in the home, and every other
// credential variable gone; codex and agy cannot run so.
func TestMachineLoginEnv(t *testing.T) {
	home := "/w/homes/agents/a_1"
	host := []string{"PATH=/bin", "HOME=/u", "ANTHROPIC_API_KEY=sk-ant-x", "CLAUDE_CODE_OAUTH_TOKEN=t",
		"CLAUDE_SECURESTORAGE_CONFIG_DIR=/elsewhere", "CLAUDE_CODE_USE_BEDROCK=1", "ANTHROPIC_CONFIG_DIR=/other/profile"}
	out, ok := MachineLoginEnv(mustInfo(t, "claude"), home, host)
	if !ok {
		t.Fatal("claude cannot run on the machine's login from a home of its own")
	}
	m := envMap(out)
	if v, set := m["CLAUDE_SECURESTORAGE_CONFIG_DIR"]; !set || v != "" {
		t.Errorf("store variable %q (set %v), want set and empty", v, set)
	}
	if m["CLAUDE_CONFIG_DIR"] != filepath.Join(home, ".claude") {
		t.Errorf("config folder %q", m["CLAUDE_CONFIG_DIR"])
	}
	for _, k := range []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK"} {
		if _, set := m[k]; set {
			t.Errorf("%s still set", k)
		}
	}
	if got := m["ANTHROPIC_CONFIG_DIR"]; got != filepath.Join(home, ".config/anthropic") {
		t.Errorf("profile folder %q, want in the home", got)
	}
	if m["HOME"] != "/u" || m["PATH"] != "/bin" {
		t.Errorf("HOME or PATH changed: %v", out)
	}
	for _, h := range []string{"codex", "agy", "opencode"} {
		if _, ok := MachineLoginEnv(mustInfo(t, h), home, host); ok {
			t.Errorf("%s runs on the machine's login from a home of its own", h)
		}
	}
}

// TestMachineLoginCommand: the settings layer clears every credential
// variable and holds every folder a login could be found in, the machine's
// store at nothing, so no settings.json of the home or the folder moves one.
func TestMachineLoginCommand(t *testing.T) {
	args := MachineLoginCommand(mustInfo(t, "claude"), "/h", []string{"-p"})
	if len(args) != 3 || args[0] != "--settings" || args[2] != "-p" {
		t.Fatalf("args %q", args)
	}
	var s struct {
		Env          map[string]string `json:"env"`
		APIKeyHelper *string           `json:"apiKeyHelper"`
	}
	if err := json.Unmarshal([]byte(args[1]), &s); err != nil {
		t.Fatal(err)
	}
	if v, ok := s.Env["CLAUDE_CODE_OAUTH_TOKEN"]; !ok || v != "" {
		t.Errorf("oauth token not cleared in settings: %v", s.Env)
	}
	if v, ok := s.Env["CLAUDE_SECURESTORAGE_CONFIG_DIR"]; !ok || v != "" {
		t.Errorf("store variable %q (set %v) in the settings layer, want set and empty", v, ok)
	}
	if s.Env["CLAUDE_CONFIG_DIR"] != "/h/.claude" || s.Env["ANTHROPIC_CONFIG_DIR"] != "/h/.config/anthropic" {
		t.Errorf("folders not pinned in settings: %v", s.Env)
	}
	if s.APIKeyHelper == nil || *s.APIKeyHelper != "" {
		t.Error("apiKeyHelper not off")
	}
	if got := MachineLoginCommand(mustInfo(t, "codex"), "/h", []string{"x"}); !slices.Equal(got, []string{"x"}) {
		t.Errorf("codex args %q", got)
	}
}

// TestKeyHomeNeverReachesTheMachinesLogin: a turn on a key in an agent's
// own home keeps every store the tool could find a login in pointed into
// that home and every login variable cleared, in its environment and in its
// settings layer, so it cannot fall back to the machine's login, box or no
// box. The variables the key's wire sets stay the wire's.
func TestKeyHomeNeverReachesTheMachinesLogin(t *testing.T) {
	home := "/w/homes/agents/a_1"
	for _, name := range []string{"claude", "codex", "agy"} {
		h, _ := Get(name)
		info := h.Info()
		wireEnv, wireArgs := h.Wire("http://127.0.0.1:1/s/x/t/y")
		host := []string{"PATH=/bin", "HOME=/u"}
		for _, k := range info.HomeLogin.Clear {
			host = append(host, k+"=machine-value")
		}
		for k := range info.HomeLogin.Stores {
			host = append(host, k+"=") // the machine's default login
		}
		env := append(slices.Clone(host), wireEnv...)
		m := envMap(KeyHomeEnv(info, home, env, wireEnv))
		for k, rel := range info.HomeLogin.Stores {
			if m[k] != filepath.Join(home, rel) {
				t.Errorf("%s: store %s is %q, want in the home", name, k, m[k])
			}
		}
		wire := envMap(wireEnv)
		for _, k := range info.HomeLogin.Clear {
			v, set := m[k]
			if w, ok := wire[k]; ok {
				if v != w {
					t.Errorf("%s: wire's %s changed to %q", name, k, v)
				}
				continue
			}
			if set {
				t.Errorf("%s: %s still set to %q", name, k, v)
			}
		}
		if sw, val, _ := HomeSwitch(info, home); m[sw] != val {
			t.Errorf("%s: switch %s is %q", name, sw, m[sw])
		}
		args := KeyHomeCommand(info, home, wireEnv)
		if !slices.Equal(args[:len(info.HomeLogin.Pin)], info.HomeLogin.Pin) {
			t.Errorf("%s: pin missing: %q", name, args)
		}
		if info.HomeLogin.Settings == nil {
			continue
		}
		// Folded with the wire's --settings after it, the wire's values win
		// and every store stays in the home.
		all := CombineSettings(h, append(append(args, wireArgs...), "-p"))
		var s struct {
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal([]byte(all[1]), &s); err != nil {
			t.Fatal(err)
		}
		for k, rel := range info.HomeLogin.Stores {
			if s.Env[k] != filepath.Join(home, rel) {
				t.Errorf("%s: settings store %s is %q", name, k, s.Env[k])
			}
		}
		if s.Env["ANTHROPIC_BASE_URL"] != "http://127.0.0.1:1/s/x/t/y" {
			t.Errorf("%s: the wire's base URL lost: %v", name, s.Env)
		}
		if v, ok := s.Env["CLAUDE_CODE_OAUTH_TOKEN"]; !ok || v != "" {
			t.Errorf("%s: oauth token not cleared in settings", name)
		}
	}
}

// TestKeyHomeKeepsTheKeysWire: an API-key wire's placeholder survives the
// pins, in the environment and in the folded settings.
func TestKeyHomeKeepsTheKeysWire(t *testing.T) {
	h, _ := Get("claude")
	a := h.(interface {
		WireAPI(APIWire) ([]string, []string)
	})
	wireEnv, wireArgs := a.WireAPI(APIWire{Base: "http://127.0.0.1:1/b", Placeholder: "abs_placeholder"})
	args := KeyHomeCommand(h.Info(), "/h", wireEnv)
	all := CombineSettings(h, append(append(args, wireArgs...), "-p"))
	var s struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal([]byte(all[1]), &s); err != nil {
		t.Fatal(err)
	}
	if s.Env["ANTHROPIC_AUTH_TOKEN"] != "abs_placeholder" {
		t.Errorf("placeholder lost: %v", s.Env)
	}
}

func TestOnlyToolsIsStrict(t *testing.T) {
	h, _ := Get("claude")
	with := h.Args(Turn{Tools: "http://127.0.0.1:1/api/v0/mcp", OnlyTools: true, Prompt: "hi"})
	without := h.Args(Turn{Tools: "http://127.0.0.1:1/api/v0/mcp", Prompt: "hi"})
	if !slices.Contains(with, "--strict-mcp-config") {
		t.Errorf("OnlyTools: no --strict-mcp-config in %q", with)
	}
	if slices.Contains(without, "--strict-mcp-config") {
		t.Errorf("a turn without OnlyTools is strict: %q", without)
	}
	if !slices.Contains(with, "--mcp-config") {
		t.Error("the tool server is gone")
	}
}

// TestKeyHomeKeepsAnEnvKey: a wire that puts its key in the environment
// (OpenRouter with the person's own key, not a stand-in) keeps it there.
func TestKeyHomeKeepsAnEnvKey(t *testing.T) {
	h, _ := Get("claude")
	wireEnv, _ := h.WireOpenRouter(OpenRouterWire{Base: "http://127.0.0.1:1/b", Key: "or-key", Model: "x/y"})
	env := append([]string{"PATH=/bin", "CLAUDE_CODE_OAUTH_TOKEN=machine"}, wireEnv...)
	m := envMap(KeyHomeEnv(h.Info(), "/h", env, wireEnv))
	if m["ANTHROPIC_AUTH_TOKEN"] != "or-key" {
		t.Errorf("the wire's key is gone: %v", m)
	}
	if _, set := m["CLAUDE_CODE_OAUTH_TOKEN"]; set {
		t.Error("oauth token kept")
	}
}
