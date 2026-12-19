package harness

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"time"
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
		// agy usage --json is its status command (readAgyUsage). It asks
		// Google (loadCodeAssist, then retrieveUserQuotaSummary): 6.5 to 6.8
		// seconds signed in, 1.8 signed out, which asks nothing (agy 1.5.25,
		// 2026-12-07), so it gets a longer timeout than --version.
		StatusArgs:    []string{"usage", "--json"},
		StatusTimeout: 12 * time.Second,
		ReadStatus:    readAgyUsage,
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
		// --output-format stream-json ends with a result line; an error end
		// has status ERROR and why in error (agy 1.6.0, 2026-12-17, no login:
		// "authentication failed or timed out").
		ErrorEnd: &ErrorEnd{When: map[string]any{"result.status": "ERROR"}, Text: "result.error"},
		Access: []Access{
			// The names agy models listed on its own login (agy 1.6.1,
			// 2026-12-20, macOS 13, the account then in the Keychain):
			// Gemini Helium and Hydrogen, four levels each. The list is the
			// account's, from Google's fetchAvailableModels: that morning
			// another account in the same Keychain item resolved the same
			// alias to "Gemini Neon (High)". AnyModel lets a person name a
			// model this list lacks; agy refuses one the account does not
			// have ("is not recognized as a known model"). Before: the
			// Hydrogen names only (agy 1.5.21, 2026-12-02).
			{Kind: Subscription, Label: "Antigravity's own login", Models: []string{
				"gemini-helium-low", "gemini-helium-medium", "gemini-helium-high", "gemini-helium-xhigh",
				"gemini-4-hydrogen-low", "gemini-4-hydrogen-medium", "gemini-4-hydrogen-high", "gemini-4-hydrogen-xhigh"}, AnyModel: true},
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
		// agy 1.6.4 reads its instructions there, and its skills under config/.
		Instructions: "GEMINI.md", Skills: "config/skills",
		// "/help me" answered "/help takes no arguments" and made no call; with
		// text before it the same words reached the model (agy 1.6.4, 2027-01-01).
		SlashCommands: true,
		// Up to 0.7.8 a session's home linked the person's login file and
		// agy 1.6.1's empty marker (agyUnifiedSession), and on macOS their
		// Keychains folder. An agent's home that still holds one loses it
		// (HomeLinks, run's UnlinkPerson).
		HomeLinks: []string{agyLoginFile, agyUnifiedSession},
		// agy has no login command: run agy and it asks for a Google
		// sign-in. On macOS it keeps the login in the Keychain item
		// "gemini" (agy 1.5.29, self-updated 2026-12-11, macOS 13; no login
		// file is left under ~/.gemini), from agy 1.6.1 with account
		// "antigravity-unified", and it looks there only when its home holds
		// the empty file agyUnifiedSession (2026-12-20, macOS 13). On Linux
		// with no Secret Service it keeps the login in a file under ~/.gemini
		// (slice 3 of 0.6.11, 2026-12-02).
		// agy has no login subcommand: run with no arguments it asks for a
		// Google sign-in ("Launch the CLI without arguments to sign in",
		// agy usage signed out, 1.5.25).
		LoginCommand: "agy",
		// A login of the agent's own (Info.HomeLogin), with HOME at the
		// agent's home, its switch, since agy has no ConfigEnv. Measured on
		// a Linux VM, agy 1.6.1, 2026-12-22:
		//
		//   - agy picks its token storage by whether it sees an SSH session.
		//     With SSH_CONNECTION, SSH_CLIENT or SSH_TTY set and not empty
		//     it logs "Using file-based token storage because SSH session
		//     detected"; with them unset or empty it logs "Failed to load
		//     stored token from keyring, falling back to file" and uses a
		//     file. So a sign-in over SSH and a turn without SSH must see
		//     the same: the three are cleared on the turn, the probe and the
		//     line (HomeLoginLine), never set.
		//   - A sign-in run as env -u SSH_CONNECTION -u SSH_CLIENT -u
		//     SSH_TTY DBUS_SESSION_BUS_ADDRESS=disabled: HOME=<home> agy
		//     wrote the login to <home>/.gemini/antigravity-cli/antigravity-
		//     oauth-token-unified (Files), and <home>/.config/antigravity/
		//     credential-user-scope.
		//   - agy usage --json with HOME=<home> then read it (SUCCESS), from
		//     a shell with no SSH variables and from a systemd user service
		//     (the runner's way), with D-Bus on and with it disabled. D-Bus
		//     does not matter for reading, so it is not set.
		//   - A login the person made over SSH in their own home (12-20) was
		//     not read by a run without SSH variables. Cause not known.
		//
		// On macOS (agy 1.6.1, macOS 13.0.1, 2026-12-19, DESIGN_login_
		// folders 6a): with HOME at a new home agy could not reach the login
		// Keychain, timed out saving there after 5 s, and wrote the same
		// file in the home; the person's Keychain item was left as it was.
		// So the home holds nothing of the person's login: no HomeLinks and
		// no Keychains link go into an agent's home.
		//
		// No login subcommand: run with no arguments agy asks for a Google
		// sign-in (LoginCommand). No sign-out command. Clear: the SSH
		// variables, GEMINI_API_KEY, the one credential agy was seen to read
		// from its environment (WireAPI), and the variables Google's own
		// clients read a credential or a Vertex AI project from
		// (GOOGLE_API_KEY, GOOGLE_APPLICATION_CREDENTIALS,
		// GOOGLE_GENAI_USE_VERTEXAI, GOOGLE_CLOUD_PROJECT,
		// GOOGLE_CLOUD_LOCATION). Those are not measured on agy: clearing a
		// variable needs no measurement, since agy runs as it would on a
		// machine that never set it (2026-12-22). Set: D-Bus off
		// (DBUS_SESSION_BUS_ADDRESS=disabled:, as WireKeyModels sets it), so
		// a Linux machine with a keyring never stores the home's login
		// there, where the file check (Files) cannot see it; reading did not
		// need it either way (above).
		HomeLogin: &HomeLogin{
			Clear: []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY", "GEMINI_API_KEY",
				"GOOGLE_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_GENAI_USE_VERTEXAI", "GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_LOCATION"},
			Set:   map[string]string{"DBUS_SESSION_BUS_ADDRESS": "disabled:"},
			Files: []string{agyHomeLoginFile}},
		// A Connect before 0.6.11 kept agy's home in control's
		// subscriptions folder under this name. Nothing reads or removes
		// it, and no turn edits it.
		Leftover: "agy-home",
		// Plan usage is the body of its startup call
		// retrieveUserQuotaSummary, buckets of a fraction left (agy 1.5.21,
		// read on its own login 2026-12-02, research/2026-12-02-slice3-own-
		// login-live-checks.md), and the same buckets its status command
		// prints (readAgyUsage). Its status output names no account, so
		// readings are keyed by machine. The gateway records its calls
		// under the gemini adapter's vendor.
		Plan: &Plan{Quota: &PlanQuota{Path: "/v1internal:retrieveUserQuotaSummary", Format: QuotaBuckets}, Vendor: "gemini"},
		// The tool server comes in as an MCP server of a folder of the
		// turn's own, added to its workspace (ToolsFiles, Args).
		ToolServer: true,
		// Its tools that write a file. agy 1.6.4, 2026-12-30, on a local
		// stand-in model, the same two for five of its models: it took an
		// absolute path and file:///path, and refused a relative one and "~/x"
		// ("must be an absolute path").
		FileTools: FileTools{FileURL: true, Tools: []FileTool{
			{Tool: "write_file", Field: "Path"}, {Tool: "edit_file", Field: "Path"}}},
	}
}

// ToolsFiles: agy refuses mcpServers in --settings and reads MCP servers
// from mcp_config.json files only: ~/.gemini/config (the person's own,
// never written) and <root>/.agents of each root of its workspace, the
// folders --add-dir adds included. So a turn's server goes in
// <Turn.ToolsDir>/.agents/mcp_config.json, and Args adds that folder.
// agy 1.5.25, 2026-12-06, against a local listener with a scratch home: it
// started the servers of both a working folder's and an --add-dir folder's
// .agents/mcp_config.json (server/discover, initialize, tools/list), and sent
// a header as written, with no variable filled in ($V, ${V}, ${env:V},
// {env:V} and {{V}} each went out as typed), so the key is in the file.
func (agy) ToolsFiles(t Turn, key string) map[string][]byte {
	if t.Tools == "" {
		return nil
	}
	b, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{
		ToolServer: map[string]any{"serverUrl": t.Tools, "headers": map[string]string{"Authorization": "Bearer " + key}},
	}})
	return map[string][]byte{agyToolsConfig: b}
}

// agyLoginFile is agy's own login, relative to the home (agy 1.5.25,
// 2026-12-07). On macOS agy 1.5.29 keeps no such file: its login moved to
// the Keychain item "gemini" (seen 2026-12-11). On Linux, agy with no Secret
// Service keeps its login in this file (research 2026-11-11). Named for the
// links of HomeLinks only.
const agyLoginFile = ".gemini/antigravity-cli/antigravity-oauth-token"

// agyHomeLoginFile is where agy 1.6.1 keeps a login it stores in a file,
// relative to its home (Linux, 2026-12-22; macOS when the Keychain is out
// of reach, 2026-12-19). Never read: only whether it is a regular file.
const agyHomeLoginFile = ".gemini/antigravity-cli/antigravity-oauth-token-unified"

// agyUnifiedSession is the empty file agy 1.6.1 writes in its home when it
// logs in (2026-12-20, macOS 13), and without which it never looks in the
// Keychain. It holds nothing: the login stays in the Keychain item. Named for
// the links of HomeLinks only.
const agyUnifiedSession = ".gemini/antigravity-unified-session"

// agyToolsConfig is where in a workspace root agy reads MCP servers.
const agyToolsConfig = ".agents/mcp_config.json"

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
// and GEMINI.md of its folder (Native) and of ~/.gemini. No turn is told
// its rules there, but in its message (run's toldFirst): the person's files are
// theirs, every session of an agent shares its home, and agy leaves text out and
// says nothing of it. It took 24,000 bytes of one file, and with about 60,000 in all
// it dropped the home's first (agy 1.6.4, 2027-01-01, a local stand-in model).
func (agy) OwnInstructions([]string, string) string { return "agy_no_instruction_flag" }

// Native: agy reads the AGENTS.md and the GEMINI.md of its working folder,
// git repository or not, into its system prompt as user rules (checked live
// with a marker in each, read back from the request).
func (agy) Native(_ *os.Root, name string) bool { return name == "AGENTS.md" || name == "GEMINI.md" }

// ResumeID is the conversation_id of the result line --output-format
// stream-json prints when the turn ends, with its status.
func (agy) ResumeID(line []byte, current string) string {
	var v struct {
		Result struct {
			ConversationID string `json:"conversation_id"`
			Status         string `json:"status"`
		} `json:"result"`
	}
	if json.Unmarshal(line, &v) == nil && v.Result.Status != "" && resumeIDShape.MatchString(v.Result.ConversationID) {
		return v.Result.ConversationID
	}
	return current
}

// agyMessageMax bounds a turn's whole message, in bytes. agy cuts a user
// message at 192,000 bytes, its own wrapper of about 420 included, and still
// exits 0 (agy 1.6.0, 2026-12-17; 1.6.4, 2026-12-31), so a longer one would
// lose its end unseen.
const agyMessageMax = 190_000

// Refuse: a message agy could cut (agyMessageMax). Turn.Prompt is all of it:
// what the turn is told and any earlier turns come before the person's words.
func (agy) Refuse(t Turn) string {
	if n := len(t.Prompt); n > agyMessageMax {
		return fmt.Sprintf("this turn's message is %d bytes, and Antigravity takes at most %d, so the turn did not start. That counts your prompt and what AgentBus puts before it: the rules, the agent's role and any earlier turns. Shorten the prompt, the rules or the role.", n, agyMessageMax)
	}
	return ""
}

// AgySubagentsUnkept is what each agy turn records on its turn.started
// (Info.AlwaysOff, Unkept).
const AgySubagentsUnkept = "Antigravity cannot turn its own subagents off, so they stay on."

func (agy) Args(t Turn) []string {
	a := []string{"--input-format", "stream-json", "--output-format", "stream-json", "--settings", agySettings(t)}
	// With its limits off (Turn.LimitsOff) its checks are off:
	// every tool call is approved, outside the copy too (--dangerously-
	// skip-permissions, listed in agy --help, 1.5.18, 2026-11-28: re-check
	// live; agy --help, 1.6.4, 2026-12-30). agy has no sandbox of its
	// own to turn off: AgentBus never passes --sandbox.
	if t.LimitsOff() {
		a = append(a, "--dangerously-skip-permissions")
	}
	if t.ResumeID != "" {
		a = append(a, "--conversation", t.ResumeID)
	}
	if t.Model != "" {
		a = append(a, "--model", t.Model)
	}
	// The turn's tool server (ToolsFiles).
	if t.Tools != "" && t.ToolsDir != "" {
		a = append(a, "--add-dir", t.ToolsDir)
	}
	return a
}

// StdinPrompt: the prompt as the one user message agy reads with
// --input-format stream-json, a JSON object on one line. Not as --print's
// value: other processes can read an argument, and Linux starts no process
// with one of 128 KiB or more (#543).
func (agy) StdinPrompt(t Turn) string {
	b, _ := json.Marshal(map[string]any{"event": "user", "message": map[string]any{
		"role": "user", "content": []map[string]string{{"type": "text", "text": t.Prompt}},
	}})
	return string(b) + "\n"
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
	// session's home (Home files), and the turn's tool server (ToolsFiles),
	// whose calls control decides. Read-only turns retired in
	// 0.6 (B12): a review runs like any turn, so it gets the mcp rule too.
	allow = append(allow, "mcp(*)")
	if t.LimitsOff() {
		allow = append(allow, "write_file(*)", "edit_file(*)")
	} else {
		for _, f := range t.Writes.Edit {
			allow = append(allow, "write_file("+f+")", "edit_file("+f+")")
		}
	}
	allow = append(allow, "command(*)")
	for _, p := range t.Writes.Protect {
		deny = append(deny, "write_file("+p+")", "edit_file("+p+")")
	}
	// A turn with no edit folder may still not write its folder.
	if len(t.Writes.Edit) == 0 {
		deny = append(deny, "write_file(*)", "edit_file(*)")
	}
	perm := map[string][]string{"allow": allow}
	if len(deny) > 0 {
		perm["deny"] = deny
	}
	// With its checks off agy reads and writes outside its folder too, as the
	// machine allows.
	v := map[string]any{"allowNonWorkspaceAccess": t.LimitsOff(), "permissions": perm}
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

// readAgyUsage reads agy usage --json. Each shape below was seen on agy
// 1.5.25, 2026-12-07, and has a test of its exact text (agy_test.go):
//
//   - Signed in: exit 0, and on stdout one JSON object whose
//     command.data.groups[].buckets[] each have an id ("gemini-weekly"), a
//     window ("weekly"), remaining_fraction (0.9496623873710632) and
//     reset_time ("2026-12-13T22:51:26Z"). It names no account. Login yes,
//     with a reading per bucket.
//   - Signed out: exit 1, stdout empty, stderr "Error: Please sign in to
//     view account usage. Launch the CLI without arguments to sign in."
//     (a home with no sign-in; no network call). Login no.
//   - Not eligible: exit 1, stderr "Error: Eligibility check failed: " and
//     Google's reason, then "Please verify your account in your browser to
//     continue:" and a link (Google's loadCodeAssist reply with
//     ineligibleTiers, as a local listener served it). The reason Google
//     gave a blocked account was "Your current account is not eligible for
//     Antigravity, because it is not currently available in your location."
//     (agy turns, 2026-12-06). Login ineligible.
//   - A failed eligibility call says "Error: Eligibility check failed:
//     request failed with empty body (code 404)" and exit 1: that says
//     nothing of the login, so it reads unknown, as does any other end.
func readAgyUsage(o StatusOutput) StatusReading {
	switch {
	case o.Code == 0:
		return StatusReading{Login: LoginYes, Plan: agyUsagePlan(o.Stdout)}
	case o.Code != 1:
		return StatusReading{Login: LoginUnknown}
	case strings.Contains(o.Stderr, "Please sign in"):
		return StatusReading{Login: LoginNo}
	}
	lower := strings.ToLower(o.Stderr)
	if strings.Contains(lower, "eligibility check failed:") &&
		(strings.Contains(lower, "not eligible") || strings.Contains(lower, "verify your account")) {
		return StatusReading{Login: LoginIneligible}
	}
	return StatusReading{Login: LoginUnknown}
}

// agyUsagePlan is the buckets of agy usage --json's stdout as readings:
// UsedPercent is (1 - remaining_fraction) * 100, rounded, as the gateway
// reads the same buckets from retrieveUserQuotaSummary (gateway/plan.go),
// and the window is the bucket's id, as the gateway names it (bucketId).
// A bucket with no id or no fraction is left out; nothing else of the
// output is kept.
func agyUsagePlan(stdout string) []PlanReading {
	var v struct {
		Command struct {
			Data struct {
				Groups []struct {
					Buckets []struct {
						ID                string   `json:"id"`
						Window            string   `json:"window"`
						RemainingFraction *float64 `json:"remaining_fraction"`
						ResetTime         string   `json:"reset_time"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(stdout)), &v) != nil {
		return nil
	}
	var out []PlanReading
	for _, g := range v.Command.Data.Groups {
		for _, b := range g.Buckets {
			if b.ID == "" || len(b.ID) > 64 || b.RemainingFraction == nil || math.IsNaN(*b.RemainingFraction) {
				continue
			}
			rem := min(max(*b.RemainingFraction, 0), 1)
			p := PlanReading{Window: b.ID, WindowMinutes: agyWindowMinutes(b.Window, b.ID), UsedPercent: math.Round((1 - rem) * 100)}
			if t, err := time.Parse(time.RFC3339Nano, b.ResetTime); err == nil {
				u := t.UTC()
				p.ResetsAt = &u
			}
			out = append(out, p)
		}
	}
	return out
}

// agyWindowMinutes is a bucket's length: its window, else its id's suffix,
// as the gateway reads bucket ids. 0 when neither says.
func agyWindowMinutes(window, id string) int {
	switch {
	case window == "weekly" || strings.HasSuffix(id, "-weekly"):
		return 10080
	case window == "5h" || strings.HasSuffix(id, "-5h"):
		return 300
	}
	return 0
}
