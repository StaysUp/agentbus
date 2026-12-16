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
		// Its invoke_agent tool is allowed by its default policy
		// (policies/agents.toml), and no flag denies a tool, so its turns
		// run with its subagents on and each says so (Unkept), as agy's do.
		AlwaysOff: []Off{{Name: "subagents", Kept: false, Note: GeminiSubagentsUnkept}},
		// tool:edit picks its approval mode (Args): auto_edit with an edit rule,
		// else default, which a headless run cannot ask in, so an ask turns
		// edits off, as forbid does.
		ToolRules: []ToolRule{{Name: "edit"}},
		// Where the Gemini CLI sends its Gemini API calls (WireAPI sets it).
		OwnEndpointEnv: geminiBaseURLEnv,
		// A Gemini API key set in Settings (APIKey), recorded by
		// adapter/gemini as agy's is. Its own Google sign-in reaches the
		// service by CODE_ASSIST_ENDPOINT (Wire), but control cannot connect
		// that sign-in yet, so it is listed, disabled. It speaks the Gemini
		// format only, so OpenRouter cannot serve it.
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
		// $HOME/.gemini. GEMINI_CLI_HOME moves the home that folder is in,
		// not the folder, so it is not a ConfigEnv: TurnEnv keeps it on the
		// turn's HOME.
		ConfigDir: ".gemini",
		// Every turn runs in the session's own home (Refuse refuses one
		// that does not, Turn.OwnHome), and a walled turn always does. The
		// Gemini CLI saves its user settings
		// whenever it changes one, a migration of an old key on start
		// included (migrateDeprecatedSettings, then saveSettings, settings.ts
		// at v0.70.0), and the sign-in TurnEnv selects is part of what it
		// saves. In the person's own home that could write the key's
		// sign-in into their ~/.gemini/settings.json; in the session's home
		// it writes only there. Its own state (sessions, logs, history) is in
		// the same folder, so it needs no State.
		WallHome: true,
	}
}

// geminiBaseURLEnv is where the Gemini CLI sends its Gemini API calls,
// geminiSettingsFile a folder's own settings file
// (Storage.getWorkspaceSettingsPath), geminiHomeEnv the variable that
// replaces the home the Gemini CLI keeps .gemini in, geminiAuthOverrideEnv
// the variable that selects its sign-in, and geminiSandboxEnv the variable
// that picks its own sandbox.
const (
	geminiBaseURLEnv      = "GOOGLE_GEMINI_BASE_URL"
	geminiSettingsFile    = ".gemini/settings.json"
	geminiHomeEnv         = "GEMINI_CLI_HOME"
	geminiAuthOverrideEnv = "GEMINI_CLI_AUTH_OVERRIDE"
	geminiSandboxEnv      = "GEMINI_SANDBOX"
)

// geminiKeySignIn is the Gemini CLI's name for the Gemini API key as its
// sign-in (AuthType.USE_GEMINI).
const geminiKeySignIn = "gemini-api-key"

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

// WireAPI: the Gemini API at the service, with the placeholder as
// GEMINI_API_KEY. So set, the Gemini CLI sent POST
// $GOOGLE_GEMINI_BASE_URL/v1beta/models/<model>:streamGenerateContent?alt=sse
// with the key in x-goog-api-key, the call agy makes on a key, and nothing
// else. GOOGLE_GEMINI_BASE_URL alone selects its "gateway" sign-in, which a
// headless run refuses ("Invalid auth method selected.", config/auth.ts), so
// TurnEnv selects the key's sign-in. Control's relay swaps the key set in
// Settings in for the placeholder, so the child never holds it.
func (gemini) WireAPI(w APIWire) (env, args []string) {
	return []string{geminiBaseURLEnv + "=" + w.Base, "GEMINI_API_KEY=" + w.Placeholder}, nil
}

// WireOpenRouter is never used: the Gemini CLI offers no OpenRouter access
// (Info).
func (gemini) WireOpenRouter(OpenRouterWire) (env, args []string) { return nil, nil }

// maxGeminiFolderSettings bounds what RefuseFolder reads of a folder's
// settings file.
const maxGeminiFolderSettings = 1 << 20

// RefuseFolder: --skip-trust trusts the turn's folder (Args), so the Gemini
// CLI merges the folder's .gemini/settings.json over the user settings, the
// sign-in TurnEnv selects included (GEMINI_CLI_AUTH_OVERRIDE is applied to
// the user settings only, settings.ts at v0.70.0). A folder file that sets
// security.auth could choose another sign-in, such as vertex-ai or a Google
// login, whose calls go to Google directly with whatever Google credentials
// the runner has, and AgentBus would record none of them. So the turn is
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

// GeminiNotOwnHome is why a turn that would run in the person's own home is
// refused (Info.WallHome, Turn.OwnHome).
const GeminiNotOwnHome = "the Gemini CLI runs only in a home of the session's own, and this turn would run in your own home, where it can save the API key's sign-in into ~/.gemini/settings.json; set this agent's mode to Copy or Sandbox"

// Refuse: a turn in the person's own home (Turn.OwnHome false) is refused,
// since the Gemini CLI could save the sign-in TurnEnv selects into their
// settings (Info.WallHome). The gateway's guard does not
// read the Gemini format, so forbid and ask could only be the Gemini CLI's
// own rules, which a command in another shape passes, and a headless run has
// no person to ask. Tool and API rules are checked elsewhere (control and
// tool gate).
func (gemini) Refuse(t Turn) string {
	if !t.OwnHome {
		return GeminiNotOwnHome
	}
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

// GeminiSubagentsUnkept is what each Gemini CLI turn records on its
// turn.started (Info.AlwaysOff, Unkept).
const GeminiSubagentsUnkept = "The Gemini CLI cannot turn its own subagents off, so they stay on."

// TurnEnv: three variables of the Gemini CLI that would move a turn off what
// AgentBus set up for it.
//
//   - GEMINI_CLI_HOME replaces the home the Gemini CLI keeps .gemini in
//     (homedir()), so one inherited from the runner, or loaded from a .env
//     of the trusted folder (a variable the environment leaves unset), would
//     make the turn read that home's settings and sign-in, never the
//     session's home, and keep its sessions there. It is always the turn's
//     HOME; with no HOME it is set empty, which homedir() reads as unset.
//   - GEMINI_CLI_AUTH_OVERRIDE selects the Gemini API key as the sign-in: the
//     Gemini CLI applies it over the user settings' security.auth.selectedType
//     when it loads them (settings.ts at v0.70.0), and with it still takes its
//     base URL from GOOGLE_GEMINI_BASE_URL (contentGenerator.ts). A folder's
//     settings are merged after the user settings, so RefuseFolder refuses one
//     that sets the sign-in.
//   - In AgentBus's wall (Turn.InWall) the Gemini CLI's own sandbox is off:
//     GEMINI_SANDBOX=false, which it reads before --sandbox and before any
//     tools.sandbox setting, the person's or a cloned project's
//     (getSandboxCommand: "environment variable takes precedence"). So it
//     neither starts a container nor wraps its commands in a sandbox of its
//     own (createSandboxManager: none without a sandbox command) inside the
//     wall. AgentBus never passes --sandbox.
//
// Read in the Gemini CLI's bundle at 0.70.0 (config/sandboxConfig.ts,
// core/utils/paths.ts homedir), 2026-12-01, and its source at v0.70.0
// (packages/cli/src/config/settings.ts), 2026-12-03.
func (gemini) TurnEnv(t Turn, env []string) []string {
	set := []string{geminiHomeEnv + "=" + envValue(env, "HOME"), geminiAuthOverrideEnv + "=" + geminiKeySignIn}
	if t.InWall {
		set = append(set, geminiSandboxEnv+"=false")
	}
	return set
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
// "*", every command (Sandbox's default allow), is the bare --allowed-tools
// run_shell_command: a tool name with no arguments is an allow rule with no
// argsPattern and no narrowing deny (mapToolsToRules), so every command runs
// and every other tool keeps its default. Narrower rules beside it would add
// nothing, so only it is passed.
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
