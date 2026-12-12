package harness

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// On a Gemini API key, the Gemini CLI gets the placeholder as GEMINI_API_KEY
// and the service as GOOGLE_GEMINI_BASE_URL; TurnEnv selects the key as its
// sign-in (TestGeminiTurnEnv), which the base URL alone would not.
func TestGeminiAPIKey(t *testing.T) {
	h, ok := Get("gemini")
	if !ok {
		t.Fatal("gemini is not registered")
	}
	env, args := h.WireAPI(APIWire{Base: "http://127.0.0.1:9/s/x/t/t_1/key/gemini", Placeholder: "abs_placeholder", Model: "m"})
	if len(args) != 0 || !slices.Equal(env, []string{"GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:9/s/x/t/t_1/key/gemini", "GEMINI_API_KEY=abs_placeholder"}) {
		t.Errorf("wire %q %q", env, args)
	}
	// One key serves agy and the Gemini CLI.
	k, ak := h.Info().APIKey, agy{}.Info().APIKey
	if k == nil || *k != *ak {
		t.Errorf("APIKey %+v, agy's %+v", k, ak)
	}
	if h.Info().OwnEndpointEnv != "GOOGLE_GEMINI_BASE_URL" {
		t.Errorf("own endpoint %q", h.Info().OwnEndpointEnv)
	}
	// Every walled turn runs in the session's own home, where the Gemini
	// CLI may save the sign-in TurnEnv selects; it links nothing of the
	// person's home in, since its own sign-in is not offered.
	if i := h.Info(); !i.WallHome || len(i.HomeLinks) != 0 || i.ConfigEnv != "" || i.ConfigDir != ".gemini" {
		t.Errorf("home: wall home %t, links %q, config %q %q", i.WallHome, i.HomeLinks, i.ConfigEnv, i.ConfigDir)
	}
}

// Its own Google sign-in is listed but cannot be used yet, and OpenRouter
// cannot serve it. The wire stays as measured, for when control can connect
// that sign-in.
func TestGeminiSignIn(t *testing.T) {
	h, _ := Get("gemini")
	if harnessOffers(h, Subscription) || harnessOffers(h, "") || harnessOffers(h, OpenRouter) || !harnessOffers(h, API) {
		t.Errorf("access %+v", h.Info().Access)
	}
	env, args := h.Wire("http://127.0.0.1:9/s/x/t/t_1")
	if len(args) != 0 || !slices.Equal(env, []string{"CODE_ASSIST_ENDPOINT=http://127.0.0.1:9/s/x/t/t_1", "GOOGLE_GENAI_USE_GCA=true"}) {
		t.Errorf("wire %q %q", env, args)
	}
}

func TestGeminiArgs(t *testing.T) {
	h, _ := Get("gemini")
	head := []string{"--output-format", "stream-json", "--skip-trust", "--approval-mode"}
	for _, c := range []struct {
		name string
		t    Turn
		want []string
	}{
		// No edit rule: the default policy, which refuses edits and commands.
		{"plain", Turn{Prompt: "hi"}, []string{"default", "--prompt=hi"}},
		{"edits, allow list", Turn{Writes: Writes{Edit: []string{"/w/f"}}, Allow: []string{"tool:*", "api:x", "go test", "agentbus-api", "  "}, Prompt: "hi"},
			[]string{"auto_edit", "--allowed-tools", "run_shell_command(go test)", "--allowed-tools", "run_shell_command(agentbus-api)", "--prompt=hi"}},
		// A comma would split the flag's value, a parenthesis end the rule
		// and a glob widen it: such an entry allows nothing.
		{"unsafe names", Turn{Allow: []string{"a,b", "x) run_shell_command(rm", "rm *"}, Prompt: "hi"}, []string{"default", "--prompt=hi"}},
		// "*" is every command: the whole shell tool, no narrowing, and no
		// other tool approved by it.
		{"every command", Turn{Writes: Writes{Edit: []string{"/w"}}, Allow: []string{"*", "tool:*"}, Prompt: "hi"},
			[]string{"auto_edit", "--allowed-tools", "run_shell_command", "--prompt=hi"}},
		{"every command beside narrower ones", Turn{Allow: []string{"go test", " * ", "make"}, Prompt: "hi"},
			[]string{"default", "--allowed-tools", "run_shell_command", "--prompt=hi"}},
		{"resume and model", Turn{ResumeID: "4bd2e7a1-0c94-4f18-b670-820084213439", Model: "gemini-2.5-flash", Prompt: "next"},
			[]string{"default", "--resume", "4bd2e7a1-0c94-4f18-b670-820084213439", "--model", "gemini-2.5-flash", "--prompt=next"}},
		// The prompt is --prompt's own value, never a flag.
		{"dash prompt", Turn{Prompt: "--model x"}, []string{"default", "--prompt=--model x"}},
	} {
		if got, want := h.Args(c.t), append(slices.Clone(head), c.want...); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", c.name, got, want)
		}
	}
	// Outside Copy (Direct, and a Sandbox turn in the wall) no turn
	// auto-approves every tool.
	for _, inWall := range []bool{false, true} {
		for _, a := range h.Args(Turn{InWall: inWall, Writes: Writes{Edit: []string{"/w"}}, Allow: []string{"make"}}) {
			if a == "yolo" || a == "--yolo" || a == "-y" {
				t.Errorf("in wall %t: a turn auto-approves every tool: %q", inWall, a)
			}
		}
	}
	// Copy has no permission rules: its checks are off, so yolo, and no
	// --allowed-tools, the resume and the model kept.
	for _, c := range []struct {
		name string
		t    Turn
		want []string
	}{
		{"copy", Turn{InWall: true, NoChecks: true, Prompt: "hi"}, []string{"yolo", "--prompt=hi"}},
		{"copy, edits, allow, resume, model", Turn{InWall: true, NoChecks: true, Writes: Writes{Edit: []string{"/w"}}, Allow: []string{"make"},
			ResumeID: "4bd2e7a1-0c94-4f18-b670-820084213439", Model: "gemini-2.5-flash", Prompt: "next"},
			[]string{"yolo", "--resume", "4bd2e7a1-0c94-4f18-b670-820084213439", "--model", "gemini-2.5-flash", "--prompt=next"}},
	} {
		if got, want := h.Args(c.t), append(slices.Clone(head), c.want...); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", c.name, got, want)
		}
	}
}

// In AgentBus's wall the Gemini CLI's own sandbox is off by GEMINI_SANDBOX,
// which wins over --sandbox and every tools.sandbox setting; outside it
// nothing is set. GEMINI_CLI_HOME is always the turn's HOME, so one the
// runner set is never the home the Gemini CLI reads, and with no HOME it is
// set empty, which the Gemini CLI reads as unset. GEMINI_CLI_AUTH_OVERRIDE
// always selects the Gemini API key, so the runner's value chooses no other
// sign-in.
func TestGeminiTurnEnv(t *testing.T) {
	h, _ := Get("gemini")
	home := []string{"HOME=/homes/s_1", "PATH=/bin"}
	inherited := append(slices.Clone(home), "GEMINI_CLI_HOME=/home/runner", "GEMINI_CLI_AUTH_OVERRIDE=vertex-ai")
	own := []string{"GEMINI_CLI_HOME=/homes/s_1", "GEMINI_CLI_AUTH_OVERRIDE=gemini-api-key"}
	walled := append(slices.Clone(own), "GEMINI_SANDBOX=false")
	for _, c := range []struct {
		name string
		t    Turn
		env  []string
		want []string
	}{
		{"direct", Turn{}, home, own},
		{"copy", Turn{InWall: true, NoChecks: true}, home, walled},
		{"sandbox", Turn{InWall: true}, home, walled},
		{"direct, inherited home", Turn{}, inherited, own},
		{"copy, inherited home", Turn{InWall: true, NoChecks: true}, inherited, walled},
		{"sandbox, inherited home", Turn{InWall: true}, inherited, walled},
		{"empty inherited home", Turn{}, append(slices.Clone(home), "GEMINI_CLI_HOME="), own},
		{"home with a slash", Turn{}, []string{"HOME=/homes/s_1/"}, []string{"GEMINI_CLI_HOME=/homes/s_1/", own[1]}},
		// No HOME: an inherited GEMINI_CLI_HOME is still replaced, empty.
		{"no home", Turn{InWall: true}, []string{"PATH=/bin", "GEMINI_CLI_HOME=/home/runner", "GEMINI_CLI_AUTH_OVERRIDE=vertex-ai"},
			[]string{"GEMINI_CLI_HOME=", "GEMINI_CLI_AUTH_OVERRIDE=gemini-api-key", "GEMINI_SANDBOX=false"}},
	} {
		if got := TurnEnv(h, c.t, c.env); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The resume id is the session_id of the init line --output-format
// stream-json prints first (gemini 0.70.0).
func TestGeminiResumeID(t *testing.T) {
	h, _ := Get("gemini")
	id := "4bd2e7a1-0c94-4f18-b670-820084213439"
	for _, tc := range []struct {
		line, current, want string
	}{
		{`{"type":"init","timestamp":"2026-11-22T10:00:00.000Z","session_id":"` + id + `","model":"gemini-2.5-flash"}`, "", id},
		{`{"type":"init","session_id":"` + id + `"}`, "keep", id},
		{`{"type":"result","status":"success","stats":{}}`, id, id},
		// A number is a place in --resume's list, not an id.
		{`{"type":"init","session_id":"12"}`, "", ""},
		{`{"type":"init","session_id":"--help"}`, "", ""},
		{`{"type":"message","session_id":"` + id + `"}`, "", ""},
		{`  "session_id": "` + id + `",`, "", ""},
	} {
		if got := h.ResumeID([]byte(tc.line), tc.current); got != tc.want {
			t.Errorf("%s (current %q): %q, want %q", tc.line, tc.current, got, tc.want)
		}
	}
}

// A turn in the person's own home is refused, walled or not: the Gemini CLI
// could save its sign-in there. In a home of the session's own, forbid and ask
// on shell commands refuse the turn; tool and API rules do not. Every turn
// says its subagents stay on.
func TestGeminiRefuse(t *testing.T) {
	h, _ := Get("gemini")
	for _, tr := range []Turn{{}, {InWall: true, NoChecks: true}, {InWall: true}} {
		if got := h.Refuse(tr); got != GeminiNotOwnHome {
			t.Errorf("%+v, in the person's home: %q", tr, got)
		}
	}
	for _, tr := range []Turn{{OwnHome: true}, {OwnHome: true, InWall: true, NoChecks: true}, {OwnHome: true, InWall: true}} {
		if got := h.Refuse(tr); got != "" {
			t.Errorf("%+v, in its own home, was refused: %q", tr, got)
		}
	}
	if h.Refuse(Turn{OwnHome: true, Forbid: []string{"tool:subagent"}, Ask: []string{"api:x"}}) != "" {
		t.Error("a turn with tool and API rules only was refused")
	}
	if !strings.Contains(h.Refuse(Turn{OwnHome: true, Forbid: []string{"git push"}}), "forbid") {
		t.Error("forbid on a command was not refused")
	}
	if !strings.Contains(h.Refuse(Turn{OwnHome: true, Ask: []string{"curl"}}), "ask") {
		t.Error("ask on a command was not refused")
	}
	if got := Unkept(h); len(got) != 1 || got[0] != GeminiSubagentsUnkept {
		t.Errorf("unkept = %q", got)
	}
}

// A folder's .gemini/settings.json is merged over the user settings
// (the folder is trusted), so one that sets security.auth, such as
// vertex-ai, could take the turn's calls off AgentBus's recording: the turn
// is refused, and so is one the check cannot read. The sign-in TurnEnv
// selects is applied to the user settings only (TestGeminiTurnEnv).
func TestGeminiRefuseFolder(t *testing.T) {
	h, _ := Get("gemini")
	for _, c := range []struct {
		name, settings string
		want           string
	}{
		{"none", "", ""},
		{"no auth", `{"ui":{"theme":"x"},"security":{"folderTrust":{"enabled":true}}}`, ""},
		{"vertex-ai", `{"security":{"auth":{"selectedType":"vertex-ai"}}}`, "sets security.auth"},
		{"the key itself", `{"security":{"auth":{"selectedType":"gemini-api-key"}}}`, "sets security.auth"},
		{"enforced", `{"security":{"auth":{"enforcedType":"oauth-personal"}}}`, "sets security.auth"},
		{"external", `{"security":{"auth":{"useExternal":true}}}`, "sets security.auth"},
		{"with comments", "{\n// a comment \"x\"\n\"security\": /* here */ {\"auth\": {\"selectedType\": \"vertex-ai\"}}}\n", "sets security.auth"},
		{"a comment in a string", `{"ui":{"theme":"a // b /* c"},"security":{"auth":{}}}`, "sets security.auth"},
		{"auth in a comment only", "{\"ui\":{}} // \"security\":{\"auth\":{}}\n", ""},
		{"auth in a block comment only", "{\"ui\":{} /* \"security\":{\"auth\":{}} */ }", ""},
		{"not json", `{"security":`, "could not be read"},
		{"security not an object", `{"security":"x"}`, "could not be read"},
	} {
		dir := t.TempDir()
		if c.name != "none" {
			if err := os.MkdirAll(filepath.Join(dir, ".gemini"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, ".gemini", "settings.json"), []byte(c.settings), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		got := RefuseFolder(h, dir, Turn{Access: "api"})
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// A settings file that is a link out of the folder is not read, and
	// refuses the turn; a folder settings file that is a folder does too.
	dir, out := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(out, "s.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(out, "s.json"), filepath.Join(dir, ".gemini", "settings.json")); err != nil {
		t.Fatal(err)
	}
	if got := RefuseFolder(h, dir, Turn{}); !strings.Contains(got, "could not be read") {
		t.Errorf("a link out: %q", got)
	}
	dir = t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".gemini", "settings.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := RefuseFolder(h, dir, Turn{}); !strings.Contains(got, "could not be read") {
		t.Errorf("a folder: %q", got)
	}
	// Other harnesses read no such file.
	vertex := t.TempDir()
	if err := os.MkdirAll(filepath.Join(vertex, ".gemini"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vertex, ".gemini", "settings.json"), []byte(`{"security":{"auth":{"selectedType":"vertex-ai"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"claude", "codex", "agy"} {
		o, _ := Get(name)
		if got := RefuseFolder(o, vertex, Turn{}); got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// A protected file inside the folder runs the turn without edits.
func TestGeminiEdit(t *testing.T) {
	h, _ := Get("gemini")
	for _, tc := range []struct {
		folder, protect, why string
	}{
		{"/w/f", "/data/policy.toml", ""},
		{"/w/f", "/w/f2/policy.toml", ""},
		{"/w/f", "/w/f/policy.toml", "data_folder_inside"},
		{"/w/f/", "/w/f/sub/agents.json", "data_folder_inside"},
	} {
		edit, why := h.Edit([]string{tc.folder}, []string{tc.protect})
		if why != tc.why || (why == "") != (len(edit) == 1) {
			t.Errorf("%s with %s: edit %q why %q, want why %q", tc.folder, tc.protect, edit, why, tc.why)
		}
	}
}

// The Gemini CLI reads its folder's GEMINI.md by itself; a turn's hint has
// no place in it.
func TestGeminiContext(t *testing.T) {
	h, _ := Get("gemini")
	if !h.Native(nil, "GEMINI.md") || h.Native(nil, "AGENTS.md") || h.Native(nil, "CLAUDE.md") {
		t.Error("Native")
	}
	if h.OwnInstructions(nil, "/f") == "" {
		t.Error("a hint would be given")
	}
	if i := h.Info(); i.ToolServer || i.Replay != "" || i.ConfigDir != ".gemini" || i.ConfigEnv != "" {
		t.Errorf("info %+v", i)
	}
}
