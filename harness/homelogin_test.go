package harness

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// Every entry that keeps a login in an agent's home has the switch, a
// status command and the vendor's own sign-in and sign-out; codex pins file
// storage on its command line (DESIGN_login_folders 4), claude pins nothing.
// agy keeps none yet (L4).
func TestHomeLoginIsData(t *testing.T) {
	for _, h := range registry {
		i := h.Info()
		if i.HomeLogin == nil {
			continue
		}
		if i.ConfigEnv == "" || len(i.StatusArgs) == 0 || len(i.HomeLogin.Login) == 0 || len(i.HomeLogin.Logout) == 0 {
			t.Errorf("%s: a home login needs ConfigEnv, StatusArgs, Login and Logout", i.Name)
		}
	}
	want := map[string][]string{
		"claude": nil,
		"codex":  {"-c", `cli_auth_credentials_store="file"`},
	}
	for name, pin := range want {
		h, _ := Get(name)
		hl := h.Info().HomeLogin
		if hl == nil || !slices.Equal(hl.Pin, pin) {
			t.Errorf("%s: home login %+v, want pin %q", name, hl, pin)
		}
	}
	if h, _ := Get("agy"); h.Info().HomeLogin != nil {
		t.Error("agy keeps a home login: L4 decides that")
	}
	codex, _ := Get("codex")
	if got := HomeCommand(codex.Info(), "/h", []string{"login"}); !slices.Equal(got, []string{"-c", `cli_auth_credentials_store="file"`, "login"}) {
		t.Errorf("codex's sign-in: %q", got)
	}
}

// claudeSources are the credential sources Claude Code's docs name
// (code.claude.com/docs/en/authentication, "Authentication precedence",
// and /env-vars, read 2026-12-21, claude 2.1.353), each with what a command
// on a home's login must see: "" for a variable that selects another
// credential, and the folder in the home "/h" for one that names where a
// credential is kept. Named here, not read from the harness's data, so a
// source left out of the data fails.
var claudeSources = map[string]string{
	"CLAUDE_CONFIG_DIR": "/h/.claude", "CLAUDE_SECURESTORAGE_CONFIG_DIR": "/h/.claude", "ANTHROPIC_CONFIG_DIR": "/h/.config/anthropic",
	"ANTHROPIC_AUTH_TOKEN": "", "ANTHROPIC_API_KEY": "", "CLAUDE_CODE_OAUTH_TOKEN": "",
	"CLAUDE_CODE_OAUTH_REFRESH_TOKEN": "", "CLAUDE_CODE_OAUTH_SCOPES": "",
	"ANTHROPIC_PROFILE": "", "ANTHROPIC_FEDERATION_RULE_ID": "", "ANTHROPIC_ORGANIZATION_ID": "",
	"CLAUDE_CODE_USE_BEDROCK": "", "CLAUDE_CODE_USE_VERTEX": "", "CLAUDE_CODE_USE_FOUNDRY": "",
	"CLAUDE_CODE_USE_MANTLE": "", "CLAUDE_CODE_USE_ANTHROPIC_AWS": "", "CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD": "",
}

// codexSources are codex's (codex-rs/login/src/auth/manager.rs on main,
// read 2026-12-21, codex-cli 0.164.0).
var codexSources = map[string]string{
	"CODEX_HOME": "/h/.codex", "CODEX_ACCESS_TOKEN": "", "CODEX_API_KEY": "", "OPENAI_API_KEY": "",
}

// Round 1, P1 (2026-12-21): a command on a home's login gets every
// credential source at the value AgentBus gives it, whatever the
// environment held: a selector removed, a store pointed into the home.
func TestHomeLoginEnvHoldsOnlyThePins(t *testing.T) {
	for name, want := range map[string]map[string]string{"claude": claudeSources, "codex": codexSources} {
		h, _ := Get(name)
		env := []string{"PATH=/bin"}
		for k := range want {
			env = append(env, k+"=inherited")
		}
		got := HomeLoginEnv(h.Info(), "/h", env)
		if !slices.Contains(got, "PATH=/bin") {
			t.Errorf("%s: PATH went", name)
		}
		for k, v := range want {
			gv, ok := envSetOf(got, k)
			switch {
			case v == "" && ok:
				t.Errorf("%s: the command got %s=%q", name, k, gv)
			case v != "" && gv != v:
				t.Errorf("%s: %s=%q, want %q", name, k, gv, v)
			}
		}
	}
}

// Round 2, finding 1 (2026-12-21): claude takes env from settings files
// the agent (its home's settings.json) or its folder can write, so every
// pin is also in the turn's own --settings, the layer above them, with the
// two settings that run a command for a credential off. codex's files set
// no variable of its own, so it has no settings layer to pin.
func TestHomeLoginPinsInTheSettingsLayer(t *testing.T) {
	claude, _ := Get("claude")
	argv := HomeCommand(claude.Info(), "/h", []string{"auth", "status"})
	i := slices.Index(argv, "--settings")
	if i < 0 || i+1 >= len(argv) || !slices.Equal(argv[len(argv)-2:], []string{"auth", "status"}) {
		t.Fatalf("claude's home command %q has no --settings before its own arguments", argv)
	}
	var set struct {
		Env                 map[string]string `json:"env"`
		APIKeyHelper        *string           `json:"apiKeyHelper"`
		CustomHeadersHelper *string           `json:"customHeadersHelper"`
	}
	if err := json.Unmarshal([]byte(argv[i+1]), &set); err != nil {
		t.Fatal(err)
	}
	for k, v := range claudeSources {
		if gv, ok := set.Env[k]; !ok || gv != v {
			t.Errorf("--settings env %s=%q (set %v), want %q", k, gv, ok, v)
		}
	}
	if set.APIKeyHelper == nil || *set.APIKeyHelper != "" || set.CustomHeadersHelper == nil || *set.CustomHeadersHelper != "" {
		t.Errorf("the credential helpers are not off: %s", argv[i+1])
	}
	codex, _ := Get("codex")
	if codex.Info().HomeLogin.Settings != nil {
		t.Error("codex has a settings layer: pin it, and say why")
	}
}

// A turn's --settings blocks join their env blocks key by key: the wire's
// gateway URL stays beside a home login's pins.
func TestCombineSettingsJoinsEnv(t *testing.T) {
	claude, _ := Get("claude")
	got := CombineSettings(claude, []string{"--settings", `{"env":{"ANTHROPIC_BASE_URL":"http://gw","ANTHROPIC_API_KEY":""},"apiKeyHelper":""}`,
		"--settings", `{"env":{"CLAUDE_CODE_OAUTH_TOKEN":""},"customHeadersHelper":""}`, "-p"})
	var set struct {
		Env map[string]string `json:"env"`
	}
	if len(got) != 3 || got[0] != "--settings" || json.Unmarshal([]byte(got[1]), &set) != nil {
		t.Fatalf("%q", got)
	}
	if set.Env["ANTHROPIC_BASE_URL"] != "http://gw" || len(set.Env) != 3 || !strings.Contains(got[1], `"customHeadersHelper":""`) {
		t.Errorf("joined %s", got[1])
	}
}

// envSetOf is the value of name in env, and whether it is there.
func envSetOf(env []string, name string) (string, bool) {
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == name {
			return v, true
		}
	}
	return "", false
}

// The line a runner reports for a home is the tool's own sign-in, with the
// switch at the home and the pin, quoted for a shell.
func TestHomeLoginLine(t *testing.T) {
	claude, _ := Get("claude")
	codex, _ := Get("codex")
	for _, c := range []struct {
		info       Info
		home, want string
	}{
		{claude.Info(), "/r/homes/a_1", "CLAUDE_CONFIG_DIR=/r/homes/a_1/.claude claude auth login"},
		{codex.Info(), "/r/homes/a_1", `CODEX_HOME=/r/homes/a_1/.codex codex -c 'cli_auth_credentials_store="file"' login`},
		{claude.Info(), "/r/my homes/a_1", `CLAUDE_CONFIG_DIR='/r/my homes/a_1/.claude' claude auth login`},
	} {
		if got := HomeLoginLine(c.info, c.home); got != c.want {
			t.Errorf("%s: %s, want %s", c.info.Name, got, c.want)
		}
	}
}

// Round 4, P1 and P2 (2026-12-21): the agent's home of a tool that can keep
// a login there holds nothing of the person's login. Held as data: such a
// harness has a switch, so HOME never moves to the agent's home and no
// HomeLinks go there, and each of its LocalLoginLinks is in its config
// folder, which a turn on the person's login gets as a folder of its own.
func TestHomeLoginHarnessLinksNothingIntoTheHome(t *testing.T) {
	for _, h := range registry {
		i := h.Info()
		if len(i.LocalLoginLinks) > 0 && i.ConfigEnv == "" {
			t.Errorf("%s: LocalLoginLinks need a ConfigEnv, so they go in a folder of the turn's own", i.Name)
		}
		for _, l := range i.LocalLoginLinks {
			if !strings.HasPrefix(l, i.ConfigDir+"/") {
				t.Errorf("%s: local login link %s is not in its config folder %s", i.Name, l, i.ConfigDir)
			}
		}
		if i.HomeLogin != nil && (i.ConfigEnv == "" || len(i.HomeLinks) > 0) {
			t.Errorf("%s keeps a login in an agent's home but would link the person's files there", i.Name)
		}
	}
}
