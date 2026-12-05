package harness

import (
	"encoding/json"
	"os"
	"strings"
)

// agy is the Antigravity CLI, Google's agent harness for Gemini.
//
// Everything here was measured on agy 1.5.5 on 2026-11-11, signed in with a
// Google account, unless it says otherwise.
type agy struct{}

func (agy) Info() Info {
	return Info{
		Name:    "agy",
		Label:   "Antigravity",
		Product: "the Antigravity CLI",
		// https://antigravity.google/docs/getting-started?tab=cli, macOS /
		// Linux; read 2026-12-01.
		Install: "curl -fsSL https://antigravity.google/cli/install.sh | bash",
		// agy has no offline sign-in status command, so a runner reports
		// it found but says nothing of its sign-in.
		StatusArgs: nil,
		// agy has no switch that turns its own subagents off: a deny rule on
		// invoke_subagent did not stop one. Its turns run, and each says so
		// on its turn.started (his call, 2026-11-13; Unkept).
		AlwaysOff: []Off{{Name: "subagents", Kept: false, Note: AgySubagentsUnkept}},
		// Where agy sends its Code Assist calls (Wire sets it). On a Gemini
		// key agy called GOOGLE_GEMINI_BASE_URL only, never CLOUD_CODE_URL
		// (agy 1.5.21, 2026-12-01, both at local listeners).
		OwnEndpointEnv: "CLOUD_CODE_URL",
		// Only its own Google login on the turn's machine, or a Gemini API
		// key set in Settings (APIKey).
		// It speaks the Gemini format only, so OpenRouter cannot serve it.
		Access: []Access{
			// The names agy models listed on its own login (agy 1.5.21,
			// 2026-12-02); gemini-3.8-flash-medium, listed before, was
			// refused as not a known model that day.
			{Kind: Subscription, Label: "Antigravity's own login", Models: []string{"gemini-4-hydrogen-low", "gemini-4-hydrogen-medium", "gemini-4-hydrogen-high", "gemini-4-hydrogen-xhigh"}, AnyModel: true},
			{Kind: OpenRouter, Label: "OpenRouter key", Disabled: true, Models: []string{}},
			{Kind: API, Label: "Gemini API key", Models: []string{}, AnyModel: true},
		},
		// The Gemini API takes a key in x-goog-api-key
		// (ai.google.dev/api, read 2026-11-13), and agy sends it there
		// (WireAPI).
		APIKey: &APIKey{Name: "gemini", Label: "Gemini API key", URL: "https://generativelanguage.googleapis.com", Header: "X-Goog-Api-Key", Format: FormatGemini},
		// agy keeps its settings, conversations and sign-in under
		// $HOME/.gemini; no variable moves that folder. A home of its own
		// starts signed out (agy then prints a login link and waits).
		ConfigDir: ".gemini",
		// agy has no login command: run agy and it asks for a Google
		// sign-in. On macOS it keeps the login in the Keychain item
		// "gemini"; on Linux in a file under ~/.gemini (slice 3 of 0.6.11,
		// 2026-12-02: the unmodified agy passed Google's eligibility check
		// on its own login, walled in Copy and Sandbox).
		Keychain: []string{"gemini"},
		// A Connect before 0.6.11 kept agy's home in control's
		// subscriptions folder under this name. Nothing reads it; it goes
		// when the person removes agy's stored token.
		Leftover: "agy-home",
		// Plan usage is the body of its startup call
		// retrieveUserQuotaSummary, buckets of a fraction left (agy 1.5.21,
		// read on its own login 2026-12-02, research/2026-12-02-slice3-own-
		// login-live-checks.md). agy has no status command, so readings are
		// keyed by machine.
		Plan: &Plan{Quota: &PlanQuota{Path: "/v1internal:retrieveUserQuotaSummary", Format: QuotaBuckets}},
	}
}

// Wire: agy sends every Code Assist call, model calls included, to
// CLOUD_CODE_URL when it is set, else to https://daily-cloudcode-pa.googleapis.com.
// GOOGLE_GEMINI_BASE_URL is for a Gemini API key only (agy 1.5.0,
// 2026-11-04). The service routes /v1internal: to that host (cmd/agentbus).
func (agy) Wire(baseURL string) (env, args []string) {
	return []string{"CLOUD_CODE_URL=" + baseURL}, nil
}

// WireAPI: the Gemini API at the service, with the placeholder as
// GEMINI_API_KEY; the turn's --settings names the gemini provider
// (agySettings). agy 1.5.8 so set, with a scratch HOME and no sign-in, sent
// POST $GOOGLE_GEMINI_BASE_URL/v1beta/models/<model>:streamGenerateContent?alt=sse
// with the key in X-Goog-Api-Key and nothing in Authorization, and asked no
// sign-in (2026-11-13, against a local listener, with a fake key). Control's
// relay swaps the key set in Settings in for the placeholder, so the child
// never holds it, and no Keychain or login is involved.
func (agy) WireAPI(w APIWire) (env, args []string) {
	return []string{"GOOGLE_GEMINI_BASE_URL=" + w.Base, "GEMINI_API_KEY=" + w.Placeholder}, nil
}

// WireKeyModels: agy on a Gemini API key takes as --model only the models
// it knows, not the Gemini API's catalogue: "gemini-2.5-flash-preview-tts",
// from that catalogue, was refused with "invalid model selection ... is not
// recognized as a known model or custom model in settings" and its own list,
// before any call (agy 1.5.9, 2026-11-14, his own run). agy models, with
// the gemini provider in --settings (before the subcommand: "models
// --settings" is refused) and any GEMINI_API_KEY, prints that list as
// "slug<TAB>label" lines, such as gemini-3.8-flash-low<TAB>Gemini 3.8 Flash
// (Low), with no sign-in and no call: a local listener as
// GOOGLE_GEMINI_BASE_URL got nothing, and a turn so set took both the slug
// and the label as --model (agy 1.5.9, 2026-11-14, a scratch HOME and a
// placeholder key). With no GEMINI_API_KEY it lists nothing. The base URL
// is a loopback port nothing listens on, so a later agy that did ask the
// API could send the placeholder nowhere.
func (agy) WireKeyModels(placeholder string) (env, args []string) {
	return []string{"GEMINI_API_KEY=" + placeholder, "GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:9", "DBUS_SESSION_BUS_ADDRESS=disabled:"},
		[]string{"--settings", `{"modelProvider":"gemini"}`, "models"}
}

// WireOpenRouter is never used: agy offers no OpenRouter access (Info).
func (agy) WireOpenRouter(OpenRouterWire) (env, args []string) { return nil, nil }

// Edit: agy's permission rules hold paths, as Claude Code's do; a name that
// cannot go in one gets no edit rule.
// Temporary glue: mapping tool:edit to agy's edit rules.
func (agy) Edit(folders, protect []string) ([]string, string) {
	for _, f := range folders {
		if !ruleSafe(f) {
			return nil, "folder_shape"
		}
	}
	for _, p := range protect {
		if !ruleSafe(p) {
			return nil, "protected_file_shape"
		}
	}
	return folders, ""
}

// OwnInstructions: agy has no flag or setting that adds to its system prompt
// for one run. What it reads as instructions are rule files: the AGENTS.md
// and GEMINI.md of its folder (Native) and of ~/.gemini. Writing either would
// change the person's own files, so a turn's hint is left out.
func (agy) OwnInstructions([]string, string) string { return "agy_no_instruction_flag" }

// OwnTools is never asked: agy takes no tool server yet (Info.ToolServer).
func (agy) OwnTools([]string, string) string { return "" }

// Native: agy reads the AGENTS.md and the GEMINI.md of its working folder,
// git repository or not, into its system prompt as user rules (checked live
// with a marker in each, read back from the request).
func (agy) Native(_ *os.Root, name string) bool { return name == "AGENTS.md" || name == "GEMINI.md" }

// ResumeID is the conversation_id of the one JSON object --output-format json
// prints when the turn ends, with its status.
func (agy) ResumeID(line []byte, current string) string {
	if v, ok := decodeLine(line); ok && v.Status != "" && resumeIDShape.MatchString(v.ConversationID) {
		return v.ConversationID
	}
	return current
}

// Refuse: the gateway's guard does not read the Gemini format, so forbid
// could only be agy's own prefix rule, which a command in another shape
// passes. Tool and API rules are checked elsewhere (control and tool gate).
func (agy) Refuse(t Turn) string {
	hasShellRules := func(list []string) bool {
		for _, r := range list {
			f := strings.Fields(r)
			if len(f) > 0 && !strings.HasPrefix(f[0], "tool:") && !strings.HasPrefix(f[0], "api:") {
				return true
			}
		}
		return false
	}
	if hasShellRules(t.Forbid) {
		return "forbid in the Sandbox tab (Settings > Sandbox) is not enforced for agy yet; remove it, or use " + "claude or codex"
	}
	if hasShellRules(t.Ask) {
		return "ask in the Sandbox tab (Settings > Sandbox) is not enforced for agy yet; remove it, or use " + "claude or codex"
	}
	return ""
}

// AgySubagentsUnkept is what each agy turn records on its turn.started
// (Info.AlwaysOff, Unkept).
const AgySubagentsUnkept = "Antigravity cannot turn its own subagents off, so they stay on."

func (agy) Args(t Turn) []string {
	a := []string{"--output-format", "json", "--settings", agySettings(t)}
	// Copy has no permission rules (his call, 2026-11-28): with its checks
	// off every tool call is approved, outside the copy too (--dangerously-
	// skip-permissions, listed in agy --help, 1.5.18, 2026-11-28: re-check
	// live). A Sandbox turn keeps agy's checks. agy has no sandbox of its
	// own to turn off in the wall: AgentBus never passes --sandbox.
	if t.NoChecks {
		a = append(a, "--dangerously-skip-permissions")
	}
	if t.ResumeID != "" {
		a = append(a, "--conversation", t.ResumeID)
	}
	if t.Model != "" {
		a = append(a, "--model", t.Model)
	}
	// agy takes no argument after its flags (a stray one is an error), so
	// the prompt is --print's value, joined with "=": it can never be read
	// as a flag, and -p alone would take the next flag as its prompt.
	return append(a, "--print="+t.Prompt)
}

// agySettings is the --settings value of a turn: settings.json keys for this
// run only, never saved. Its "permissions" replaces the person's own for the
// run (checked live: with an empty allow list, a command their settings
// allow was refused), so the turn gets exactly these rules. Headless agy
// refuses any tool call no rule allows, and a deny rule wins over an allow.
//
//   - read_file(<folder>), write_file(<folder>), edit_file(<folder>): that
//     folder and everything under it, and not a folder whose name only
//     starts the same (checked: <folder>2 was refused).
//   - command(<cmd>): the command and any arguments after it.
//   - write_file(*), edit_file(*), command(*): every one.
//
// allowNonWorkspaceAccess false: outside its folder, agy reads only what a
// read_file rule allows.
func agySettings(t Turn) string {
	allow := []string{}
	var deny []string
	// Every turn may call the MCP servers the person copied into the
	// session's home (Home files). Read-only turns retired in 0.6 (B12): a
	// review runs like any turn, so it gets the mcp rule too.
	allow = append(allow, "mcp(*)")
	for _, f := range t.Writes.Edit {
		allow = append(allow, "write_file("+f+")", "edit_file("+f+")")
	}
	for _, c := range t.Allow {
		if c == "*" {
			allow = append(allow, "command(*)") // every command; the gateway still gates forbid and ask
			continue
		}
		if !strings.HasPrefix(c, "tool:") && !strings.HasPrefix(c, "api:") && ruleSafe(c) {
			allow = append(allow, "command("+c+")")
		}
	}
	for _, p := range t.Writes.Protect {
		deny = append(deny, "write_file("+p+")", "edit_file("+p+")")
	}
	// A turn with no edit rule (edit = "none") may still not write its folder.
	if len(t.Writes.Edit) == 0 {
		deny = append(deny, "write_file(*)", "edit_file(*)")
	}
	perm := map[string][]string{"allow": allow}
	if len(deny) > 0 {
		perm["deny"] = deny
	}
	// With its checks off (a Copy turn) agy reads and writes outside its
	// folder too, as the wall allows (Copy has no permission rules).
	v := map[string]any{"allowNonWorkspaceAccess": t.NoChecks, "permissions": perm}
	if t.Access == API {
		// The Gemini API, with the key in GEMINI_API_KEY (WireAPI):
		// "Set modelProvider: \"gemini\" in settings.json, export
		// GEMINI_API_KEY" (agy's changelog). Set for this run only, so the
		// person's own settings never change.
		v["modelProvider"] = "gemini"
	}
	b, _ := json.Marshal(v)
	return string(b)
}
