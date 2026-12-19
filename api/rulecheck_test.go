package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/staysup/agentbus/settings"
)

// patchRules sends a PATCH of the permissions and returns the status and
// body.
func patchRules(t *testing.T, e *env, body string) (int, string) {
	t.Helper()
	resp, out := send(t, e, "PATCH", "/api/v0/settings/permissions", "*", body)
	return resp.StatusCode, out
}

// A tool rule no agent applies is refused when saved, with a reason that
// names the entry, the agents and why. Each case is an issue's own, which
// main saved and then ignored.
func TestUnappliedToolRuleRefusedAtSave(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		// #386: Claude Code's own tool names, which nothing decides; the
		// reason points at tool:edit (Claude Code 2.1.325, 2026-12-10).
		{"#386 tool:Edit and tool:Write", `{"forbid":["tool:Edit","tool:Write"]}`, []string{
			`forbid entry "tool:Edit" cannot apply`, `forbid entry "tool:Write" cannot apply`,
			"no agent (claude, codex, agy and opencode)", "did you mean tool:edit? It turns Claude Code's Edit, Write and NotebookEdit on or off"}},
		// #387: no agent can hold an edit for a person; an ask turned
		// Claude's edit tools off, as forbid does.
		{"#387 ask tool:edit", `{"ask":["tool:edit"],"forbid":[]}`, []string{
			`ask entry "tool:edit" cannot apply`, "claude, codex, agy and opencode cannot hold tool:edit for a person", "use forbid tool:edit"}},
		// #417 (and PR #418's case): no agent has a tool rule named read.
		{"#417 forbid tool:read", `{"allow":["*","tool:*"],"forbid":["tool:read"]}`, []string{
			`forbid entry "tool:read" cannot apply`, `follows a tool rule named "read"`, "the tool rules are tool:*, tool:edit, tool:list_participants, tool:send_mail, tool:read_mail, tool:set_mail_cursor, tool:ask_agent"}},
		{"#417 forbid tool:Read", `{"forbid":["tool:Read"]}`, []string{`forbid entry "tool:Read" cannot apply`}},
		// A command the guard reads as other words never matches one.
		{"a chain", `{"forbid":["git add && git commit"]}`, []string{
			`forbid entry "git add && git commit" cannot apply`, `the guard reads it as 2 commands ("git add", "git commit")`}},
		{"time in front", `{"ask":["time make"]}`, []string{`the guard reads it as the command "make"`}},
		{"quotes", `{"allow":["echo \"hi\""]}`, []string{`write it as "echo hi"`}},
		{"a variable", `{"forbid":["rm $HOME"]}`, []string{"known only when the command runs"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := settingsEnv(t)
			code, out := patchRules(t, e, tc.body)
			var reply Error
			if code != 400 || json.Unmarshal([]byte(out), &reply) != nil {
				t.Fatalf("%s: %d %s, want 400", tc.body, code, out)
			}
			for _, w := range tc.want {
				if !strings.Contains(reply.Error, w) {
					t.Errorf("%s: the reason lacks %q:\n%s", tc.body, w, out)
				}
			}
			// Nothing of it was stored.
			if _, got := send(t, e, "GET", "/api/v0/settings/permissions", "", ""); strings.Contains(got, `"not_applying":[{`) {
				t.Errorf("a refused save left an entry:\n%s", got)
			}
		})
	}
}

// The rules that do apply are saved as before: tool:edit allowed or
// forbidden, an AgentBus tool by any list (the tool gate holds an ask), a
// call tool with its method, the catch-alls, and commands the guard reads.
func TestAppliedRulesSaved(t *testing.T) {
	t.Parallel()
	e, _ := settingsEnv(t)
	for _, body := range []string{
		`{"allow":["go test","git -C repo push","sudo rm","curl http://localhost:3000","tool:edit","tool:call_api:POST"]}`,
		`{"ask":["*","tool:*","tool:ask_agent","tool:call_api","git push"]}`,
		`{"forbid":["tool:edit","tool:run_command","rm -rf","git push --force"]}`,
	} {
		code, out := patchRules(t, e, body)
		if code != 200 {
			t.Fatalf("%s: %d %s, want 200", body, code, out)
		}
		if !strings.Contains(out, `"not_applying":[]`) {
			t.Errorf("%s: not_applying is not empty:\n%s", body, out)
		}
	}
}

// An entry stored before the check is never removed: GET lists it as not
// applying, with why, and a save that carries it (a PUT of what was read,
// not_applying and all) or changes another key is not refused for it. A new
// entry of the same kind still is.
func TestStoredRuleNotApplyingIsKeptAndListed(t *testing.T) {
	t.Parallel()
	e, db := settingsEnv(t)
	p := settings.DefaultPolicy()
	p.Forbid = []string{"tool:Write", "git push"}
	p.Ask = []string{"tool:edit"}
	if _, _, err := db.SetPolicy(p, settings.Any); err != nil {
		t.Fatal(err)
	}
	resp, out := send(t, e, "GET", "/api/v0/settings/permissions", "", "")
	var got PolicyAnswer
	if resp.StatusCode != 200 || json.Unmarshal([]byte(out), &got) != nil {
		t.Fatalf("GET: %d %s", resp.StatusCode, out)
	}
	if len(got.NotApplying) != 2 ||
		got.NotApplying[0].List != "ask" || got.NotApplying[0].Rule != "tool:edit" || !strings.Contains(got.NotApplying[0].Why, "cannot hold tool:edit") ||
		got.NotApplying[1].List != "forbid" || got.NotApplying[1].Rule != "tool:Write" || !strings.Contains(got.NotApplying[1].Why, "did you mean tool:edit?") {
		t.Fatalf("not_applying = %+v", got.NotApplying)
	}
	// A PUT of exactly what was read, not_applying included, is accepted
	// and keeps both entries.
	if resp, put := send(t, e, "PUT", "/api/v0/settings/permissions", "*", out); resp.StatusCode != 200 ||
		!strings.Contains(put, `"forbid":["tool:Write","git push"]`) || !strings.Contains(put, `"ask":["tool:edit"]`) {
		t.Fatalf("PUT of what GET read: %d %s", resp.StatusCode, put)
	}
	// A PATCH of another key, or of the same list keeping the entry.
	if code, out := patchRules(t, e, `{"limits":{"max_cost_usd_per_tree":2}}`); code != 200 {
		t.Fatalf("PATCH of limits: %d %s", code, out)
	}
	if code, out := patchRules(t, e, `{"forbid":["tool:Write","git push","rm -rf"]}`); code != 200 {
		t.Fatalf("PATCH keeping the stored entry: %d %s", code, out)
	}
	// A new one is refused, and the reason names only it.
	code, out := patchRules(t, e, `{"forbid":["tool:Write","tool:Edit"]}`)
	if code != 400 || !strings.Contains(out, `\"tool:Edit\"`) || strings.Contains(out, `\"tool:Write\"`) {
		t.Fatalf("PATCH adding tool:Edit: %d %s", code, out)
	}
}
