package harness

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
)

// gemini is the Gemini CLI (@google/gemini-cli), Google's open-source agent
// harness for Gemini.
//
// Everything here was read in the Gemini CLI's source at v0.70.0 (the npm
// package's bundle, packages/cli and packages/core) and checked live with
// @google/gemini-cli 0.70.0 against a local listener, unless it says
// otherwise.
type gemini struct{}

func (gemini) Info() Info {
	return Info{
		Name:    "gemini",
		Label:   "Gemini CLI",
		Product: "the Gemini CLI",
		// https://github.com/google-gemini/gemini-cli, Installation (npm);
		// the package this file was read in.
		Install: "npm install -g @google/gemini-cli",
		// The Gemini CLI has no offline sign-in status command.
		StatusArgs: nil,
		// Where the Gemini CLI sends its Gemini API calls (WireAPI sets it).
		OwnEndpointEnv: geminiBaseURLEnv,
		// A Gemini API key set in Settings (APIKey), recorded by
		// adapter/gemini as agy's is. Its own Google sign-in reaches the
		// service by CODE_ASSIST_ENDPOINT (Wire), but control cannot connect
		// that sign-in yet (no Login), and every turn runs relayed, so it is
		// listed, disabled. It speaks the Gemini format only, so OpenRouter
		// cannot serve it.
		Access: []Access{
			{Kind: Subscription, Label: "Google sign-in", Disabled: true, Models: []string{}},
			{Kind: OpenRouter, Label: "OpenRouter key", Disabled: true, Models: []string{}},
			{Kind: API, Label: "Gemini API key", Models: []string{}, AnyModel: true},
		},
		// The same key as agy's: the Gemini API takes it in x-goog-api-key,
		// and the Gemini CLI sends it there (WireAPI).
		APIKey: &APIKey{Name: "gemini", Label: "Gemini API key", URL: "https://generativelanguage.googleapis.com", Header: "X-Goog-Api-Key", Format: FormatGemini},
		// No own replay reads the Gemini format: a next turn continues the
		// session by the Gemini CLI's own --resume.
		Replay: "",
		// The Gemini CLI keeps its settings, sessions and sign-in under
		// $HOME/.gemini (GEMINI_DIR). GEMINI_CLI_HOME moves the home that
		// folder is in, not the folder, so it is not a ConfigEnv: TurnEnv
		// keeps it on the turn's HOME.
		ConfigDir: ".gemini",
	}
}

// geminiBaseURLEnv is where the Gemini CLI sends its Gemini API calls,
// geminiSettingsFile its user settings, under its HOME, geminiHomeEnv the
// variable that replaces that HOME, and geminiSandboxEnv the variable that
// picks its own sandbox. geminiSystemFile is the system settings file
// AgentBus writes in the turn's home (APIHome), and geminiSystemEnv the
// variable that names the Gemini CLI's system settings file
// (getSystemSettingsPath, packages/cli/src/config/settings.ts). A folder's
// own settings are geminiSettingsFile under the folder
// (Storage.getWorkspaceSettingsPath).
const (
	geminiBaseURLEnv   = "GOOGLE_GEMINI_BASE_URL"
	geminiSettingsFile = ".gemini/settings.json"
	geminiSystemFile   = ".gemini/agentbus-system-settings.json"
	geminiSystemEnv    = "GEMINI_CLI_SYSTEM_SETTINGS_PATH"
	// geminiAuthOverrideEnv replaces the selected sign-in (TurnEnv).
	geminiAuthOverrideEnv = "GEMINI_CLI_AUTH_OVERRIDE"
	geminiHomeEnv         = "GEMINI_CLI_HOME"
	geminiSandboxEnv      = "GEMINI_SANDBOX"
)

// geminiKeySignIn is the settings that select the Gemini API key as the
// Gemini CLI's sign-in (APIHome).
const geminiKeySignIn = `{"security":{"auth":{"selectedType":"gemini-api-key"}}}` + "\n"

// Wire: on its own Google sign-in the Gemini CLI sends every Code Assist
// call, model calls included, to CODE_ASSIST_ENDPOINT when it is set, else to
// https://cloudcode-pa.googleapis.com (code_assist/server.ts), each under
// /v1internal: (loadCodeAssist, retrieveUserQuota, listExperiments, then
// streamGenerateContent?alt=sse). GOOGLE_GENAI_USE_GCA=true selects that
// sign-in when no setting selects one (contentGenerator.ts,
// getAuthTypeFromEnv). Never used yet: the access is disabled (Info).
func (gemini) Wire(baseURL string) (env, args []string) {
	return []string{"CODE_ASSIST_ENDPOINT=" + baseURL, "GOOGLE_GENAI_USE_GCA=true"}, nil
}

// WireRelay: as Wire, with the placeholder as GOOGLE_CLOUD_ACCESS_TOKEN: with
// GOOGLE_GENAI_USE_GCA set, the Gemini CLI takes that token as its sign-in
// and asks for no login and no sign-in file (code_assist/oauth2.ts). Checked
// live: every Code Assist call carried it as its bearer. Never used yet: the
// Gemini CLI has no Login, so control has no sign-in to swap in.
func (g gemini) WireRelay(baseURL, placeholder string) (env, args []string) {
	env, args = g.Wire(baseURL)
	return append(env, "GOOGLE_CLOUD_ACCESS_TOKEN="+placeholder), args
}

// WireAPI: the Gemini API at the service, with the placeholder as
// GEMINI_API_KEY. So set, the Gemini CLI sent POST
// $GOOGLE_GEMINI_BASE_URL/v1beta/models/<model>:streamGenerateContent?alt=sse
// with the key in x-goog-api-key, the call agy makes on a key, and nothing
// else. GOOGLE_GEMINI_BASE_URL alone selects its "gateway" sign-in, which a
// headless run refuses ("Invalid auth method selected.", config/auth.ts), so
// the turn's home pins the key's sign-in (APIHome). Control's relay swaps the
// key set in Settings in for the placeholder, so the child never holds it.
func (gemini) WireAPI(w APIWire) (env, args []string) {
	return []string{geminiBaseURLEnv + "=" + w.Base, "GEMINI_API_KEY=" + w.Placeholder}, nil
}

// APIHome: the settings of the turn's home select the Gemini API key as the
// sign-in. A selected sign-in wins over the variables
// (validateNonInteractiveAuth), and with it the Gemini CLI still takes its
// base URL from GOOGLE_GEMINI_BASE_URL (contentGenerator.ts). Without a home
// of its own the turn is refused, so the person's own settings are never
// written.
//
// The selection is in two files. The Gemini CLI merges schema defaults,
// system defaults, user settings, the folder's settings, then system
// settings, the last winning (mergeSettings, settings.ts:265-291 at
// v0.70.0), so the user settings (geminiSettingsFile) lose to a folder's
// .gemini/settings.json, and the system settings (geminiSystemFile, named by
// GEMINI_CLI_SYSTEM_SETTINGS_PATH in TurnEnv) win over it. The Gemini CLI
// reads a system settings file only when it and every folder above it are
// owned by root and not writable by group or others (loadSystemFile,
// settings.ts:1689-1708; checkPosixStatsSecurity, core/src/utils/
// security.ts:373-402), and skips it with a warning otherwise. On a runner
// that is not root it skips the file, the user settings keep the selection,
// and RefuseFolder keeps a folder's settings from choosing another sign-in.
func (gemini) APIHome() map[string][]byte {
	return map[string][]byte{
		geminiSettingsFile: []byte(geminiKeySignIn),
		geminiSystemFile:   []byte(geminiKeySignIn),
	}
}

// maxGeminiFolderSettings bounds what RefuseFolder reads of a folder's
// settings file.
const maxGeminiFolderSettings = 1 << 20

// RefuseFolder: --skip-trust trusts the turn's folder (Args), so the Gemini
// CLI merges the folder's .gemini/settings.json over the user settings of
// the turn's home (APIHome). A folder file that sets security.auth could
// choose another sign-in, such as vertex-ai or a Google login, whose calls
// go to Google directly with whatever Google credentials the runner has,
// and AgentBus would record none of them. The system settings win over the
// folder's only where the Gemini CLI reads them (APIHome), so the turn is
// refused when the folder's file sets anything under security.auth, or
// cannot be read as the Gemini CLI reads it: JSON with comments
// (stripJsonComments, then JSON.parse; settings.ts, _doLoadSettings). A
// folder with no such file runs.
func (gemini) RefuseFolder(folder *os.Root, _ Turn) string {
	const name = geminiSettingsFile
	if _, err := folder.Lstat(name); errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	unread := "the folder's " + name + " could not be read, so whether it chooses the Gemini CLI's sign-in is not known; fix or remove it, or use another agent"
	f, err := OpenFile(folder, name)
	if err != nil {
		return unread
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxGeminiFolderSettings+1))
	if err != nil || len(b) > maxGeminiFolderSettings {
		return unread
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(stripJSONComments(b), &top); err != nil {
		return unread
	}
	sec, ok := top["security"]
	if !ok {
		return ""
	}
	var security map[string]json.RawMessage
	if err := json.Unmarshal(sec, &security); err != nil {
		return unread
	}
	if _, ok := security["auth"]; ok {
		return "the folder's " + name + " sets security.auth, the Gemini CLI's sign-in, which AgentBus sets for the turn; remove security.auth from it, or use another agent"
	}
	return ""
}

// stripJSONComments is b with its // and /* */ comments outside strings
// turned to spaces, newlines kept, as the Gemini CLI reads its settings
// (strip-json-comments).
func stripJSONComments(b []byte) []byte {
	out := slices.Clone(b)
	inString, escaped := false, false
	for i := 0; i < len(out); i++ {
		c := out[i]
		switch {
		case inString:
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
		case c == '"':
			inString = true
		case c == '/' && i+1 < len(out) && out[i+1] == '/':
			for ; i < len(out) && out[i] != '\n'; i++ {
				out[i] = ' '
			}
		case c == '/' && i+1 < len(out) && out[i+1] == '*':
			out[i], out[i+1] = ' ', ' '
			for i += 2; i < len(out); i++ {
				if out[i] == '*' && i+1 < len(out) && out[i+1] == '/' {
					out[i], out[i+1] = ' ', ' '
					i++
					break
				}
				if out[i] != '\n' {
					out[i] = ' '
				}
			}
		}
	}
	return out
}

// WireOpenRouter is never used: the Gemini CLI offers no OpenRouter access
// (Info).
func (gemini) WireOpenRouter(OpenRouterWire) (env, args []string) { return nil, nil }

// Edit: the Gemini CLI's edit tools change any file of its workspace, which
// is its working folder (config.ts, targetDir), and its rules hold no path,
// so a protected file inside the folder cannot be kept read only: such a
// folder runs without edits.
func (gemini) Edit(folders, protect []string) ([]string, string) {
	for _, f := range folders {
		for _, p := range protect {
			if p == f || strings.HasPrefix(p, strings.TrimSuffix(f, "/")+"/") {
				return nil, "data_folder_inside"
			}
		}
	}
	return folders, ""
}

// OwnInstructions: the Gemini CLI has no flag or setting that adds to its
// system prompt for one run: GEMINI_SYSTEM_MD replaces it. What it reads as
// instructions is the GEMINI.md of its folder (Native) and of ~/.gemini. A
// turn's hint is left out.
func (gemini) OwnInstructions([]string, string) string { return "gemini_no_instruction_flag" }

// OwnTools is never asked: the Gemini CLI takes no tool server yet
// (Info.ToolServer).
func (gemini) OwnTools([]string, string) string { return "" }

// Native: the Gemini CLI reads the GEMINI.md of its folder
// (DEFAULT_CONTEXT_FILENAME); AGENTS.md only when the person's context.fileName
// names it.
func (gemini) Native(_ *os.Root, name string) bool { return name == "GEMINI.md" }

// geminiSessionShape is a Gemini CLI session id, a random UUID
// (createSessionId). --resume reads a number as a place in its list, so only
// this shape is taken.
var geminiSessionShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ResumeID is the session_id of the init line --output-format stream-json
// prints first, with the model (nonInteractiveCli.ts). --output-format json
// prints its object over many lines, which a line cannot be read from.
func (gemini) ResumeID(line []byte, current string) string {
	if v, ok := decodeLine(line); ok && v.Type == "init" && geminiSessionShape.MatchString(v.SessionID) {
		return v.SessionID
	}
	return current
}

// Refuse: the gateway's guard does not read the Gemini format, so forbid and
// ask could only be the Gemini CLI's own rules, which a command in another
// shape passes, and a headless run has no person to ask. Tool and API rules
// are checked elsewhere (control and tool gate).
func (gemini) Refuse(t Turn) string {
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
		return "forbid in the Sandbox tab (Settings > Sandbox) is not enforced for gemini yet; remove it, or use claude or codex"
	}
	if hasShellRules(t.Ask) {
		return "ask in the Sandbox tab (Settings > Sandbox) is not enforced for gemini yet; remove it, or use claude or codex"
	}
	return ""
}

// GeminiSubagentsUnkept is what a turn with subagents off records on the
// Gemini CLI.
const GeminiSubagentsUnkept = "the Gemini CLI cannot turn its own subagents off from its command line, so subagents = false does not apply to this turn"

// TurnEnv: four variables of the Gemini CLI that would move a turn off what
// AgentBus set up for it.
//
//   - GEMINI_CLI_HOME replaces the home the Gemini CLI keeps .gemini in
//     (homedir()), so one inherited from the runner, or loaded from a .env
//     of the trusted folder (a variable the environment leaves unset), would
//     make the turn read that home's settings and sign-in, never the session
//     home's (APIHome), and keep its sessions there. It is always the turn's
//     HOME, so the child's environment holds it.
//   - In AgentBus's wall (Turn.InWall) the Gemini CLI's own sandbox is off:
//     GEMINI_SANDBOX=false, which it reads before --sandbox and before any
//     tools.sandbox setting, the person's or a cloned project's
//     (getSandboxCommand: "environment variable takes precedence"). So it
//     neither starts a container nor wraps its commands in a sandbox of its
//     own (createSandboxManager: none without a sandbox command) inside the
//     wall. AgentBus never passes --sandbox.
//   - GEMINI_CLI_SYSTEM_SETTINGS_PATH names the system settings AgentBus
//     writes in the turn's home (APIHome), whose sign-in wins over the
//     folder's settings where the Gemini CLI reads that file. It is set
//     whenever HOME is, so one inherited from the runner names no other
//     file; with no file there the Gemini CLI reads no system settings.
//   - GEMINI_CLI_AUTH_OVERRIDE replaces the user settings' selected sign-in
//     when the Gemini CLI loads its settings (settings.ts:1723-1747 at
//     v0.70.0). It is always set, empty, which the Gemini CLI ignores, so
//     neither the runner's environment nor a folder's .env (which sets only
//     a variable the environment leaves unset) chooses the sign-in.
//
// Read in the Gemini CLI's bundle at 0.70.0 (config/sandboxConfig.ts,
// core/utils/paths.ts homedir), 2026-12-01, and its source at v0.70.0
// (packages/cli/src/config/settings.ts), 2026-12-03.
func (gemini) TurnEnv(t Turn, env []string) []string {
	var set []string
	if home := envValue(env, "HOME"); home != "" {
		set = append(set, geminiHomeEnv+"="+home, geminiSystemEnv+"="+strings.TrimSuffix(home, "/")+"/"+geminiSystemFile)
	}
	set = append(set, geminiAuthOverrideEnv+"=")
	if t.InWall {
		set = append(set, geminiSandboxEnv+"=false")
	}
	return set
}

// Unkept: the Gemini CLI's default policy allows its invoke_agent tool
// (policies/agents.toml), and no flag denies a tool. As on agy, the turn runs
// and records that the setting was not kept.
func (gemini) Unkept(t Turn) []string {
	if t.NoSubagents {
		return []string{GeminiSubagentsUnkept}
	}
	return nil
}

// Args: a headless run (--prompt), its events as JSON lines. A headless run
// refuses a folder it does not trust, and --skip-trust trusts the turn's
// folder for the run only (it sets GEMINI_CLI_TRUST_WORKSPACE), so nothing is
// saved.
//
// Its default policy in a headless run refuses the tools that write or run a
// command (policies/write.toml). --approval-mode auto_edit lets its edit
// tools change files of its workspace without asking, and only with an edit
// rule; yolo only in Copy (below). Each command of allow is --allowed-tools
// run_shell_command(<cmd>): the command and any arguments after it, every
// other command still refused (policy-engine's narrowing deny). A rule with a
// comma, which the flag splits on, or a parenthesis is left out (ruleSafe).
// "*", every command (Sandbox's default allow, and settings.NoRules for
// Direct), is the bare --allowed-tools run_shell_command: a tool name with no
// arguments is an allow rule with no argsPattern and no narrowing deny
// (mapToolsToRules), so every command runs and every other tool keeps its
// default. Narrower rules beside it would add nothing, so only it is passed.
//
// Copy has no permission rules (his call, 2026-11-28): with its checks off
// (Turn.NoChecks) every tool call is approved, a command and an edit outside
// the copy too, so --approval-mode yolo, and no --allowed-tools (yolo allows
// every tool). Without it a headless Copy turn could run no command at all,
// since a Copy turn carries no allow rule. A Sandbox turn keeps the mapping
// above. Read in the Gemini CLI's bundle at 0.70.0 (approval-mode choices
// default, auto_edit, yolo, plan), 2026-12-01.
//
// The prompt is --prompt's value, joined with "=": -p takes the next flag as
// its value no more than agy's does, and the prompt is never read as a flag.
func (gemini) Args(t Turn) []string {
	a := []string{"--output-format", "stream-json", "--skip-trust"}
	if t.NoChecks {
		a = append(a, "--approval-mode", "yolo")
		return append(geminiResume(a, t), "--prompt="+t.Prompt)
	}
	mode := "default"
	if len(t.Writes.Edit) > 0 {
		mode = "auto_edit"
	}
	a = append(a, "--approval-mode", mode)
	if slices.ContainsFunc(t.Allow, func(c string) bool { return strings.TrimSpace(c) == "*" }) {
		// Every command; the gateway still gates forbid and ask.
		a = append(a, "--allowed-tools", "run_shell_command")
		return append(geminiResume(a, t), "--prompt="+t.Prompt)
	}
	for _, c := range t.Allow {
		if c = strings.TrimSpace(c); c == "" || strings.HasPrefix(c, "tool:") || strings.HasPrefix(c, "api:") || !ruleSafe(c) {
			continue
		}
		a = append(a, "--allowed-tools", "run_shell_command("+c+")")
	}
	return append(geminiResume(a, t), "--prompt="+t.Prompt)
}

// geminiResume adds the turn's --resume and --model to a.
func geminiResume(a []string, t Turn) []string {
	if t.ResumeID != "" {
		a = append(a, "--resume", t.ResumeID)
	}
	if t.Model != "" {
		a = append(a, "--model", t.Model)
	}
	return a
}
