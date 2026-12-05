package harness

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func agySettingsOf(t *testing.T, a []string) (allowNonWorkspace bool, allow, deny []string) {
	t.Helper()
	i := slices.Index(a, "--settings")
	if i < 0 || i+1 >= len(a) {
		t.Fatalf("no --settings in %q", a)
	}
	var s struct {
		AllowNonWorkspaceAccess *bool `json:"allowNonWorkspaceAccess"`
		Permissions             struct {
			Allow []string `json:"allow"`
			Deny  []string `json:"deny"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(a[i+1]), &s); err != nil || s.AllowNonWorkspaceAccess == nil || s.Permissions.Allow == nil {
		t.Fatalf("settings %s: %v", a[i+1], err)
	}
	return *s.AllowNonWorkspaceAccess, s.Permissions.Allow, s.Permissions.Deny
}

func TestAgyArgs(t *testing.T) {
	h := agy{}
	edit := Writes{Edit: []string{"/w/f"}, Protect: []string{"/w/f/policy.toml"}}
	for _, c := range []struct {
		name        string
		t           Turn
		allow, deny []string
	}{
		{"edits", Turn{Writes: edit, Allow: []string{"go test", "agentbus-api"}},
			[]string{"mcp(*)", "write_file(/w/f)", "edit_file(/w/f)", "command(go test)", "command(agentbus-api)"},
			[]string{"write_file(/w/f/policy.toml)", "edit_file(/w/f/policy.toml)"}},
		{"no edit rule", Turn{Allow: []string{"make"}},
			[]string{"mcp(*)", "command(make)"}, []string{"write_file(*)", "edit_file(*)"}},
		// "*" means every command: agy's own command(*) wildcard.
		{"every command", Turn{Writes: edit, Allow: []string{"*"}},
			[]string{"mcp(*)", "write_file(/w/f)", "edit_file(/w/f)", "command(*)"},
			[]string{"write_file(/w/f/policy.toml)", "edit_file(/w/f/policy.toml)"}},
		// A rule cannot hold a parenthesis or a glob character: such an
		// entry is left out, so it allows nothing.
		{"unsafe names", Turn{Writes: edit, Allow: []string{"x) command(rm"}},
			[]string{"mcp(*)", "write_file(/w/f)", "edit_file(/w/f)"},
			[]string{"write_file(/w/f/policy.toml)", "edit_file(/w/f/policy.toml)"}},
	} {
		c.t.Prompt = "--model x"
		a := h.Args(c.t)
		off, allow, deny := agySettingsOf(t, a)
		if off || !slices.Equal(allow, c.allow) || !slices.Equal(deny, c.deny) {
			t.Errorf("%s: allowNonWorkspace %t allow %q deny %q", c.name, off, allow, deny)
		}
		if a[len(a)-1] != "--print=--model x" || slices.Contains(a, "--model") {
			t.Errorf("%s: the prompt is not --print's own value: %q", c.name, a)
		}
	}
	a := h.Args(Turn{ResumeID: "4305987f-0c94-4f18-b670-820084213439", Model: "gemini-3.8-flash-medium", Prompt: "hi"})
	want := []string{"--conversation", "4305987f-0c94-4f18-b670-820084213439", "--model", "gemini-3.8-flash-medium", "--print=hi"}
	if !slices.Equal(a[len(a)-5:], want) || a[0] != "--output-format" || a[1] != "json" {
		t.Errorf("resume: %q", a)
	}
}

// The one object --output-format json prints (agy 1.5.5, 2026-11-11).
func TestAgyResumeID(t *testing.T) {
	h := agy{}
	line := `{"conversation_id":"4305987f-0c94-4f18-b670-820084213439","status":"SUCCESS","response":"pong\n","duration_seconds":3.07,"num_turns":1}`
	if got := h.ResumeID([]byte(line), ""); got != "4305987f-0c94-4f18-b670-820084213439" {
		t.Errorf("id %q", got)
	}
	failed := `{"conversation_id":"","status":"ERROR","response":"","error":"authentication failed or timed out"}`
	if got := h.ResumeID([]byte(failed), "keep"); got != "keep" {
		t.Errorf("a failed turn changed the id: %q", got)
	}
	for _, l := range []string{`{"conversation_id":"-x","status":"SUCCESS"}`, `{"conversation_id":"abc"}`, `pong`} {
		if got := h.ResumeID([]byte(l), ""); got != "" {
			t.Errorf("%s: id %q", l, got)
		}
	}
}

func TestAgyRefuse(t *testing.T) {
	h := agy{}
	if h.Refuse(Turn{}) != "" {
		t.Error("a plain turn refused")
	}
	if h.Refuse(Turn{Forbid: []string{"git push"}}) == "" {
		t.Error("forbid, which agy cannot keep, was not refused")
	}
	// Subagents are off on every turn: agy cannot keep it, so it runs, and
	// each turn records that it was not kept.
	if got := Unkept(h); len(got) != 1 || got[0] != AgySubagentsUnkept {
		t.Errorf("unkept = %q", got)
	}
	for _, o := range All() {
		if o.Info().Name != "agy" && len(Unkept(o)) != 0 {
			t.Errorf("%s records %q as unkept", o.Info().Name, Unkept(o))
		}
	}
	// opencode refuses forbid too, for the same reason (TestOpencodeRefuse).
	for _, o := range All() {
		if n := o.Info().Name; n != "agy" && n != "opencode" && o.Refuse(Turn{Forbid: []string{"git push"}}) != "" {
			t.Errorf("%s refused", o.Info().Name)
		}
	}
}

// agy reads its folder's AGENTS.md and GEMINI.md, and is never given them
// again; a turn's hint has no place in it.
func TestAgyContext(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	h := agy{}
	if !h.Native(root, "AGENTS.md") || !h.Native(root, "GEMINI.md") || h.Native(root, "CLAUDE.md") {
		t.Error("Native")
	}
	if h.OwnInstructions(nil, "/w") == "" {
		t.Error("a hint would be given")
	}
	if env, args := h.Wire("http://127.0.0.1:8787/s/a/t/b"); len(args) != 0 || !slices.Equal(env, []string{"CLOUD_CODE_URL=http://127.0.0.1:8787/s/a/t/b"}) {
		t.Errorf("wire %q %q", env, args)
	}
	if Offers(h.Info(), OpenRouter) || !Offers(h.Info(), API) || !Offers(h.Info(), "") {
		t.Error("access")
	}
}

// On a Gemini API key, agy gets the placeholder as GEMINI_API_KEY and the
// service as GOOGLE_GEMINI_BASE_URL, and its settings for the run name the
// gemini provider; on any other access they do not.
func TestAgyAPIKey(t *testing.T) {
	h := agy{}
	env, args := h.WireAPI(APIWire{Base: "http://127.0.0.1:9/s/x/t/t_1/key/agy", Placeholder: "abt_placeholder", Model: "m"})
	if len(args) != 0 || !slices.Equal(env, []string{"GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:9/s/x/t/t_1/key/agy", "GEMINI_API_KEY=abt_placeholder"}) {
		t.Errorf("wire %q %q", env, args)
	}
	for access, want := range map[string]bool{API: true, Subscription: false, "": false} {
		a := h.Args(Turn{Access: access, Prompt: "hi"})
		if got := strings.Contains(a[3], `"modelProvider":"gemini"`); a[2] != "--settings" || got != want {
			t.Errorf("access %q: %q", access, a)
		}
	}
	if k := h.Info().APIKey; k == nil || k.Name != "gemini" || k.Header != "X-Goog-Api-Key" || k.Format != FormatGemini {
		t.Errorf("APIKey %+v", k)
	}
}

// On its own login agy is pointed at the service by CLOUD_CODE_URL alone,
// and reads its own login where agy keeps it: the entry names its macOS
// Keychain item, as data, and nothing of agy's login is ever written by
// AgentBus (0.6.11).
func TestAgyOwnLogin(t *testing.T) {
	h := agy{}
	env, args := h.Wire("http://127.0.0.1:9/s/x/t/t_1")
	if !slices.Equal(env, []string{"CLOUD_CODE_URL=http://127.0.0.1:9/s/x/t/t_1"}) || len(args) != 0 {
		t.Fatalf("%q %q", env, args)
	}
	if i := h.Info(); !slices.Equal(i.Keychain, []string{"gemini"}) || i.Leftover != "agy-home" || !Offers(i, Subscription) {
		t.Fatalf("%+v", i)
	}
}
