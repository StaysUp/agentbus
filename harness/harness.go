// Package harness says what differs between the programs that run an
// agent's loop, such as Claude Code (claude) and the Codex CLI (codex). Each
// harness is one file of this package and one entry of the registry
// (registry). The rest of the code asks the registry and never names a
// harness itself.
//
// What a harness says: its names, how to probe it, the access it offers, how
// its child reaches the service, the command line of a turn, how to read its
// resume id from its output, and the history format own replay uses for it.
//
// It imports nothing of the module, so every other package may use it
// (cmd/agentbus/layers_test.go).
//
// To add a harness: write <name>.go with a type that implements Harness, add
// it to registry, and add its cases to cmd/agentbus/launch_integration_test.go
// (then -update-launch, and read the golden diff line by line).
package harness

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"
	"syscall"
)

// Access kinds: how a harness reaches its model.
const (
	Subscription = "subscription" // the harness's own sign-in
	OpenRouter   = "openrouter"   // an OpenRouter key, set in Settings or from an environment variable
	API          = "api"          // the vendor's own API key, set in Settings (Info.APIKey)
	None         = "none"         // no model at all: a harness with Info.NoModel
)

// History formats own replay knows (package replay).
const (
	FormatAnthropic       = "anthropic"       // Anthropic Messages, as Claude Code sends them
	FormatOpenAI          = "openai"          // the Responses API, as codex sends it
	FormatChatCompletions = "chatcompletions" // Chat Completions, as OpenCode sends them
	// FormatGemini is the Gemini API's generateContent, as agy sends it. No
	// own replay reads it; it names the API format of agy's APIKey.
	FormatGemini = "gemini"
)

// Info is what is fixed about a harness.
type Info struct {
	// Name is the harness as an agent names it, such as claude. It is also
	// the program looked up on PATH.
	Name string
	// Label is its name for a screen and for a transcript, such as Claude
	// Code.
	Label string
	// Product is what to install, for the reply when the program is
	// missing, such as "the Codex CLI".
	Product string
	// Program, when set, is the absolute path of the program a turn starts,
	// in place of Name looked up on PATH.
	Program string
	// NoModel: the harness is no agent and makes no model call. Its turn's
	// prompt is a shell command line, run as it is: it gets no instructions,
	// no tool server and no turn token, and runs with the runner's own
	// environment and home. Its turn's result is its exit code and the end of
	// its output (stdout and stderr together), and its only access is None.
	NoModel bool
	// OwnSandbox: it keeps a turn that may not edit from writing with a
	// sandbox of its own (codex's --sandbox read-only). Inside the runner's
	// sandbox that one is off (Turn.Walled), so the wall keeps the turn's
	// folder read only in its place.
	OwnSandbox bool
	// CopySandbox: in Copy mode the harness walls each command itself (its own
	// per-command sandbox, configured through Turn.Copy), so the runner does not
	// wrap the whole process. A harness without it falls back to the runner's
	// whole-process wall for a Copy turn.
	CopySandbox bool
	// StatusArgs is its own offline sign-in status command: exit 0 signed
	// in, 1 not. Its output is never read, since it can name the account.
	StatusArgs []string
	// OwnEndpointEnv names the variable that says the person already sends
	// this harness to another endpoint. A turn then refuses rather than send
	// that endpoint's credentials to the vendor.
	OwnEndpointEnv string
	// Access is each way it reaches a model, in the order a form shows them.
	Access []Access
	// Replay is the history format own replay continues its sessions in,
	// or "" when its sessions continue by the vendor's resume only.
	Replay string
	// ReplayOnOpenRouter says own replay knows its requests on OpenRouter
	// too. When false, a turn of it on OpenRouter neither gives nor takes a
	// replayed history: the turn after gets the earlier turns as text.
	ReplayOnOpenRouter bool
	// ConfigEnv names the variable that points the harness at its own
	// config folder, and ConfigDir is that folder's name in a home. A
	// harness that keeps it under HOME with no variable of its own has
	// ConfigEnv empty. A turn
	// in a home of its own (run.Config.Homes) gets HOME and
	// ConfigEnv=<home>/<ConfigDir>, so the harness reads and keeps its
	// settings, memory, plugins and transcripts there only, whatever the
	// runner's own environment says.
	ConfigEnv, ConfigDir string
	// ToolServer says the harness takes the tool server for one run by its
	// flags (Turn.Tools). False: its turns call the API with agentbus-api
	// only, and the instructions say so.
	ToolServer bool
	// ToolsHidden are the harness's own tools a turn with the tool server
	// does not get, because AgentBus tools replace them (ToolsHiddenWhy).
	// The harness's Args denies them; control names them in the turn's
	// tools.listed.
	ToolsHidden []string
	// ModelsCache is a file the unmodified harness writes in its config
	// folder of a session's home (ConfigDir) that lists the models its
	// sign-in may use, and ReadModelsCache reads only their names from it.
	// A runner reads it after each turn and reports the names to control
	// (Report.Models). Empty: none.
	ModelsCache     string
	ReadModelsCache func([]byte) []string
	// Login is its own login for the person's subscription, so they can
	// connect it once on control for the runners they own. Nil: its
	// subscription cannot be used on a runner yet.
	Login *Login
	// APIKey is the vendor's API key its access "api" uses: set once in
	// Settings, kept on control, and added by control's relay to the
	// agent's calls. Nil: it offers no access "api".
	APIKey *APIKey
	// Failures are the failures of this harness whose cause is known and
	// that its own error line does not explain (Plain).
	Failures []Failure
}

// Failure is one known failure of a harness: an error line that holds Match
// is shown as Say, plain words that say what to do.
type Failure struct {
	Match, Say string
}

// Plain is line, the error line of a failed turn of this harness, in plain
// words when it is one of Failures, else as it is. The agent's own line
// stays in the turn's error_tail.
func (i Info) Plain(line string) string {
	for _, f := range i.Failures {
		if strings.Contains(line, f.Match) {
			return f.Say
		}
	}
	return line
}

// APIKey is the vendor API a harness's access "api" reaches with a key set in
// Settings.
type APIKey struct {
	// Name is the key's name in Settings and in its API path, such as
	// anthropic (PUT /api/v0/subscriptions/anthropic/key). One key serves
	// every harness that names it.
	Name string
	// Label is its name for a screen, such as Anthropic API key.
	Label string
	// URL is the vendor's API, which control's relay sends the agent's
	// calls to, such as https://api.anthropic.com.
	URL string
	// Header names the header the key goes in, as it is, such as
	// X-Api-Key. Empty: Authorization, as "Bearer <key>".
	Header string
	// Format is the API format of its calls (FormatAnthropic, FormatOpenAI
	// or FormatGemini): which adapter records them. Control adds the key to
	// the calls that adapter records, and to no other (jobs.Upstream).
	Format string
}

// Login is a harness's own login (credentials.Manager runs it on control):
// one that prints a long-lived token, or one that keeps an OAuth sign-in in
// a file, which control renews.
type Login struct {
	// Args are the login's arguments, after the program's name.
	Args []string
	// A login that prints its token: Prefix starts every token it prints;
	// Token matches the whole token; ValidDays is how long a token works,
	// as the vendor says.
	Prefix, Token string
	ValidDays     int
	// Refused matches a line the login prints when it did not take the
	// code and waits to be asked again: the connect ends there, failed.
	// Empty: the login ends by itself.
	Refused string
	// Code matches a whole line that is a one-time code the person enters
	// at the login's link (a device login). It is shown to them.
	Code string
	// A login that keeps an OAuth sign-in in a file: Home names the
	// variable that sets its folder, File the file there, and the keys the
	// dotted JSON paths of the access token, the refresh token and the
	// account.
	Home, File                       string
	TokenKey, RefreshKey, AccountKey string
	// RenewURL and ClientID renew such a sign-in: the vendor's OAuth token
	// endpoint and its CLI's client id. AccountHeader names the header that
	// carries the account on a model call.
	RenewURL, ClientID, AccountHeader string
	// A login whose folder control keeps as the harness's own home, where
	// the harness itself renews its sign-in (agy). Keep is the folder's name
	// in control's subscriptions folder. ExpiryKey is the dotted JSON path
	// of the access token's expiry, an RFC 3339 time. Control reads only the
	// access token and that expiry, never the refresh token.
	Keep, ExpiryKey string
	// ModelsArgs are the harness's arguments that make it print the models
	// its sign-in may use, one "id<TAB>label" a line, run unmodified in its
	// home on control (agy models). Empty: none.
	ModelsArgs []string
	// RenewArgs are the harness's arguments that make it renew its own
	// sign-in in that home without a model turn. It does so only when less
	// than RenewWithinMinutes are left. RenewRefused matches what it prints
	// when the vendor refused the renewal.
	RenewArgs          []string
	RenewWithinMinutes int
	RenewRefused       string
	// Unset are variables the login and the renewal run without; Set are
	// NAME=value pairs they run with, such as a D-Bus address that reaches
	// no bus, so the sign-in never goes to a keyring.
	Unset, Set []string
	// OnlyOn is the one GOOS this login keeps its sign-in in a file on, or
	// "" for every one. OnlyOnWhy says why, for the person.
	OnlyOn, OnlyOnWhy string
}

// HomeFiles is a harness that, on a runner that holds no secret, needs files
// in the turn's own home to start: a placeholder sign-in, for one. Paths are
// relative to the home. The engine writes them before every turn, and only
// into a home of the session's own.
type HomeFiles interface {
	RelayHome(placeholder string) map[string][]byte
}

// KeyHome is a harness that, on the vendor's API key (access "api"), needs
// files in the turn's own home to start: a setting that selects the key as
// its sign-in, for one. Paths are relative to the home. The engine writes
// them before every turn, and only into a home of the session's own, as it
// does HomeFiles'.
type KeyHome interface {
	APIHome() map[string][]byte
}

// ModelServer is a harness that lists the models its sign-in may use when
// run as a model server, JSON-RPC on its standard input and output (codex
// app-server; models.AppServer reads it). Control runs it unmodified, in a
// clean home of its own and wired as a relayed turn is, for a list of its
// subscription's models.
type ModelServer interface {
	// WireModels is that run's environment and arguments: its calls go to
	// base, the relay's path for its vendor on this service, with
	// placeholder as their credential.
	WireModels(base, placeholder string) (env, args []string)
}

// KeyModelLister is a harness whose --model on an API key takes only the
// names it knows, not every model of its vendor's API, and that lists them
// itself with no sign-in and no call (agy models with the Gemini provider).
// Control runs it unmodified in a clean home of its own for the list of its
// access "api" (models.Lines reads it), in place of the vendor's
// list-models call.
type KeyModelLister interface {
	// WireKeyModels is that run's environment and arguments, with
	// placeholder as the key: the run needs one set, and never gets the
	// person's.
	WireKeyModels(placeholder string) (env, args []string)
}

// Access is one way a harness reaches a model.
type Access struct {
	Kind     string
	Label    string
	Disabled bool     // listed, but no agent can use it yet
	Models   []string // to offer; a new subscription agent names none, an OpenRouter one the first
	AnyModel bool     // any model name is accepted
}

// Offers says h can run an agent on access kind, "" being Subscription: it
// lists the kind, and not as disabled.
func Offers(info Info, kind string) bool {
	if kind == "" {
		kind = Subscription
	}
	for _, a := range info.Access {
		if a.Kind == kind {
			return !a.Disabled
		}
	}
	return false
}

// OpenRouterModels are offered first for an OpenRouter agent; any OpenRouter
// model id is accepted. Each one is listed on OpenRouter's /api/v1/models with
// "tools" among its supported parameters, since every harness calls tools.
// GLM 5.3 Flash, MiniMax M3.1 Flash, MiMo V2.6 Flash and Kimi K3.1 Pro are in
// the top ten of openrouter.ai/rankings by tokens in the week through
// 2026-11-20.
var OpenRouterModels = []string{
	"deepseek/deepseek-v4.1-flash",
	"openai/gpt-oss-120b",
	"z-ai/glm-5.3-flash",
	"minimax/minimax-m3.1-flash",
	"xiaomi/mimo-v2.6-flash",
	"moonshotai/kimi-k3.1-pro",
}

// standardAccess is a subscription, an OpenRouter key, and the vendor's API
// key (Info.APIKey), labelled apiLabel.
func standardAccess(subLabel string, subModels []string, apiLabel string) []Access {
	return []Access{
		{Kind: Subscription, Label: subLabel, Models: subModels, AnyModel: true},
		{Kind: OpenRouter, Label: "OpenRouter key", Models: OpenRouterModels, AnyModel: true},
		{Kind: API, Label: apiLabel, Models: []string{}, AnyModel: true},
	}
}

// APIWire is what a turn on the vendor's API key (access "api") needs. The
// child never gets the key: Placeholder is its credential, and control's
// relay swaps the key set in Settings in on the way out.
type APIWire struct {
	// Base is the service's path for the vendor's API under the turn's
	// base URL.
	Base string
	// Placeholder is the child's credential.
	Placeholder string
	// Model is the turn's model, or "".
	Model string
}

// OpenRouterWire is what an OpenRouter turn's child needs.
type OpenRouterWire struct {
	// Base is the service's OpenRouter path under the turn's base URL.
	Base string
	// KeyEnv names the variable that holds the key; Key is its value.
	KeyEnv, Key string
	// StandIn says Key is a per-turn stand-in (abs_...), not a real secret, so
	// it is safe in argv and control's relay swaps the real key in. True on
	// every relayed turn (agentbus up and runner); false only when the turn
	// carries the person's own real OpenRouter key from KeyEnv.
	StandIn bool
	// Model is the turn's model, or "".
	Model string
	// Provider names the provider (Providers) when the endpoint is not
	// OpenRouter's, and Label is its name for the person; both empty for
	// OpenRouter. Only a harness that offers providers reads them.
	Provider, Label string
}

// Copy is a turn's Copy-mode sandbox (DESIGN_contain_mode): the CLI's own
// per-command sandbox, configured for the session's copy. Dir empty means the
// turn is not in Copy mode, and the harness adds no sandbox settings. Only a
// harness with Info.CopySandbox reads it.
type Copy struct {
	// Dir is the session's copy, the writable root; "" means not Copy mode.
	Dir string
	// Write are extra writable paths beyond Dir: the session's own cache
	// folder, so a build keeps its cache, and the system folders a command
	// needs (run's copyCache). Never the person's own cache folders.
	Write []string
	// DenyRead are the CLI's own login files, hidden so the agent uses Connect's
	// stand-in rather than the real token. Reads are otherwise open.
	DenyRead []string
	// Hosts are extra allowed network hosts (the gateway) on top of the
	// harness's default allow-list. srt cannot open the network fully, so Copy's
	// network is an allow-list (claudeCopyDomains, read 2026-11-27).
	Hosts []string
}

// Writes is what one turn may change: the files under each folder of Edit,
// never the files of Protect.
type Writes struct {
	// Edit is the turn's folder, and its real path when that differs, when
	// edit = "session". Empty: the turn edits nothing without asking.
	Edit []string
	// Protect are the data folder's own files: the policy, the
	// instructions, the saved agents and the tokens. No turn edits them.
	Protect []string
}

// Turn is what one turn's command line is built from.
type Turn struct {
	// Hint, when not empty, goes in as an instruction of the harness's own,
	// never inside the prompt.
	Hint string
	// ResumeID, when not empty, continues that vendor conversation.
	ResumeID string
	Model    string
	Writes   Writes
	// The lists of permissions.toml. Ask commands wait for a person: the
	// gateway holds them (gateway/approvals.go), and claude lets them through
	// its own rules as Allow does, so it does not refuse one after an allow.
	Allow, Ask, Forbid []string
	// NoSubagents turns the harness's own subagents off for the turn, on
	// its command line (permissions.toml subagents = false). Its own config
	// files are never edited.
	NoSubagents bool
	// Tools, when not empty, is the address of the turn's tool server:
	// control's POST /api/v0/mcp, which serves the API as agentbus MCP tools
	// ([agent_api] tools). The harness sends the turn's own token from
	// AGENTBUS_TOKEN, read by the harness itself, so no token is in an
	// argument or a file. Wired by run flags only, never a settings file.
	Tools string
	// OwnServers are the names of the person's own MCP servers in the home
	// the turn runs in (OwnServers): what Home files copied into a session's
	// home, or this user's own on a runner that gives sessions no home. Every
	// turn loads them and may call them, reviews included (read-only retired,
	// B12). Names only: never a server's settings, which may hold a token.
	OwnServers []string
	// Copy, when its Dir is set, is the turn's Copy-mode sandbox: a harness with
	// Info.CopySandbox walls each command itself (its own per-command sandbox),
	// fenced to the copy, instead of the runner wrapping the whole process.
	Copy Copy
	// Walled says the runner's whole-agent wall (retired in 0.6.4) walls the turn in:
	// the harness's own sandbox stays off, since macOS cannot build one
	// Seatbelt sandbox inside another ("sandbox_apply: Operation not
	// permitted", measured 2026-11-11 on macOS 13.0.1). For a harness with
	// Info.OwnSandbox the wall keeps the turn's folder read only when Writes
	// allows no edit.
	Walled bool
	// Access is how the turn's agent reaches its model: "" or
	// Subscription, OpenRouter or API. A harness whose flags differ by
	// access reads it (agy's provider).
	Access string
	// Prompt is always last, after "--" or joined to its flag with "=", so
	// it is never read as a flag.
	Prompt string
}

// ToolsHiddenWhy is why a turn with the tool server does not get the tools
// of Info.ToolsHidden.
const ToolsHiddenWhy = "replaced by AgentBus tools"

// ToolServer is the name a harness gives the tool server, so its tools read
// mcp__agentbus__list_agents in claude, and the like elsewhere.
const ToolServer = "agentbus"

// Harness is one program that runs an agent's loop.
type Harness interface {
	Info() Info
	// Wire is how a subscription turn's child reaches the service at
	// baseURL: what goes into its environment, and the arguments that go
	// before the turn's own.
	Wire(baseURL string) (env, args []string)
	// WireOpenRouter is the same for a turn on an OpenRouter key.
	WireOpenRouter(w OpenRouterWire) (env, args []string)
	// WireAPI is the same for a turn on the vendor's API key (Info.APIKey).
	// Only for a harness with an APIKey.
	WireAPI(w APIWire) (env, args []string)
	// WireRelay is the same for a subscription turn on a runner that holds
	// no secret: the child's sign-in is placeholder, and control's relay
	// adds the subscription connected there (Login). Only for a harness
	// with a Login.
	WireRelay(baseURL, placeholder string) (env, args []string)
	// Edit is the edit folders a turn may get, from the turn's folder (and
	// its real path) and the files it must never edit. Empty, with why for
	// the service log, when edits must be left out.
	Edit(folders, protect []string) (edit []string, why string)
	// OwnInstructions says, with a reason for the service log, that a
	// turn's hint is left out: the person set this harness's instructions
	// themselves, or the harness has no place for them. env is the child's
	// environment.
	OwnInstructions(env []string, folder string) (why string)
	// OwnTools says, with a reason for the service log, that a turn gets no
	// tool server (Turn.Tools) though it would: the person's own setting
	// for the harness is in the way, and wins. Only for a harness with
	// Info.ToolServer.
	OwnTools(env []string, folder string) (why string)
	// Native says the harness reads the file name of the turn's folder by
	// itself, as instructions, so a turn is not given it again. folder is
	// the turn's folder; nothing outside it is read.
	Native(folder *os.Root, name string) bool
	// Args is the turn's command line, after the wire's arguments.
	Args(t Turn) []string
	// ResumeID reads one line of the child's stdout and returns the resume
	// id so far: current, or the id that line names.
	ResumeID(line []byte, current string) string
	// Refuse says why a turn of t's settings cannot run on this harness,
	// in words fit for the person, or "": a setting of permissions.toml it
	// has no way to keep. Nothing is started or stored for a refused turn.
	Refuse(t Turn) string
	// ShellWall says why the shell commands of turn t, as the launch builds
	// it, run behind a wall of this harness's own (a per-command sandbox), in
	// words fit for the agent, or "" when they run without one. Read through
	// CommandLimit only.
	ShellWall(t Turn) string
}

// CommandLimit is the one rule for a command AgentBus runs for turn t (POST
// /api/v0/commands, H1): why it would get more than t itself may do, in words
// fit for the agent, or "" when it would not. t is the turn as the launch
// builds it (run/), the same one its harness is started with, so the rule reads
// the turn's effective limits, never a guess from the workspace's kind. The
// runner records the answer on the turn's turn.started, and control decides the
// command by that record. A command has no wall of its own yet, so it runs only
// for a turn its own shell runs unwalled for:
//
//   - the turn may edit its folder (Writes.Edit): a turn kept from writing,
//     read-only or with edits forbidden, never writes through a command;
//   - the harness walls none of its shell commands (ShellWall): Claude Code's
//     per-command sandbox in a copy, codex's own sandbox everywhere;
//   - no whole-process wall holds it (Walled).
//
// The turn's command rules (allow, ask, forbid) are not a reason here: control
// decides the command line by the very rules the turn took (its token's rules
// version), as the gateway decides each of its shell commands.
//
// A method on every harness, so a new harness cannot leave its wall out
// (review P1s, 2026-11-27: codex's sandbox was missed in a copy, then
// read-only in a direct folder).
func CommandLimit(h Harness, t Turn) string {
	switch {
	case len(t.Writes.Edit) == 0:
		return "your turn may not edit its folder (edits are forbidden, or it runs read-only), and a command could write"
	case t.Walled:
		return "your turn runs inside the runner's wall"
	}
	if wall := h.ShellWall(t); wall != "" {
		return wall
	}
	return ""
}

// Unkeeper is a harness that runs some turns without keeping a setting it
// has no way to keep, rather than refusing them. Unkept says which, each in
// one plain sentence, or none; the turn records them on its turn.started.
type Unkeeper interface {
	Unkept(t Turn) []string
}

// Unkept is what h cannot keep of t's settings (Unkeeper), or none.
func Unkept(h Harness, t Turn) []string {
	if u, ok := h.(Unkeeper); ok {
		return u.Unkept(t)
	}
	return nil
}

// LoginFiler is a harness whose own sign-in files a Copy turn hides (denyRead),
// so the agent reaches its model through Connect's stand-in rather than the real
// token on disk. env is the child's environment, which locates the files.
type LoginFiler interface {
	LoginFiles(env []string) []string
}

// LoginFiles are h's own sign-in files to hide in Copy mode (LoginFiler), or
// none.
func LoginFiles(h Harness, env []string) []string {
	if l, ok := h.(LoginFiler); ok {
		return l.LoginFiles(env)
	}
	return nil
}

// SettingsCombiner is a harness whose child takes more than one --settings
// argument that must be folded into one. Claude Code is the case: the gateway
// env block (from Wire) and the Copy sandbox block (from Args) arrive as
// separate --settings, and two --settings flags are not relied on to merge.
type SettingsCombiner interface {
	CombineSettings(args []string) []string
}

// CombineSettings folds h's repeated --settings into one (SettingsCombiner), or
// returns args unchanged.
func CombineSettings(h Harness, args []string) []string {
	if c, ok := h.(SettingsCombiner); ok {
		return c.CombineSettings(args)
	}
	return args
}

// TurnEnver is a harness that takes some of a turn's settings in its child's
// environment, where no flag of its own can carry them (opencode's run config).
// TurnEnv is given the turn and the child's environment so far, the wire's
// among it, and returns the variables to set, each NAME=value, which replace
// any of the same name.
type TurnEnver interface {
	TurnEnv(t Turn, env []string) []string
}

// TurnEnv is what h sets in the child's environment for t (TurnEnver), or
// none.
func TurnEnv(h Harness, t Turn, env []string) []string {
	if e, ok := h.(TurnEnver); ok {
		return e.TurnEnv(t, env)
	}
	return nil
}

// ServerLister is a harness that reads the person's own MCP servers from the
// home its child runs in, env being the child's environment.
type ServerLister interface {
	OwnServers(env []string) []string
}

// OwnServers is the names of the MCP servers h finds in the home of env
// (ServerLister), sorted, or none.
func OwnServers(h Harness, env []string) []string {
	if l, ok := h.(ServerLister); ok {
		return l.OwnServers(env)
	}
	return nil
}

// serverNameShape is a server name that goes into a rule or a dotted config
// key as it is: no character there could end it or widen it.
var serverNameShape = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// envValue is the value of key in env, or "".
func envValue(env []string, key string) string {
	v := ""
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == key {
			v = val
		}
	}
	return v
}

// registry is every harness turns can start, in the order they are listed.
var registry = []Harness{claude{}, codex{}, agy{}, opencode{}, gemini{}, shell{}}

// planned are harnesses listed as coming, which no agent can use yet. None
// is listed now: opencode, the one that was, can run.
var planned = []Info{}

// Get returns the harness turns can start under name.
func Get(name string) (Harness, bool) {
	for _, h := range registry {
		if h.Info().Name == name {
			return h, true
		}
	}
	return nil, false
}

// All is every harness turns can start, in the order they are listed.
func All() []Harness { return registry }

// Names is the name of each harness of All.
func Names() []string {
	out := make([]string, len(registry))
	for i, h := range registry {
		out[i] = h.Info().Name
	}
	return out
}

// NameList is Names for a sentence: "claude or codex".
func NameList() string { return joinNames(Names()) }

// joinNames is the join NameList makes, so its shapes can be checked without
// changing the registry: "a", "a or b", "a, b or c".
func joinNames(n []string) string {
	if len(n) < 2 {
		return strings.Join(n, "")
	}
	return strings.Join(n[:len(n)-1], ", ") + " or " + n[len(n)-1]
}

// Planned are the harnesses listed as coming, which no agent can use yet.
func Planned() []Info { return planned }

// PlannedList is Planned's names for a sentence, as NameList does for the
// registry: "goose", or "goose or aider" once a second is planned; "" while
// none is.
func PlannedList() string {
	n := make([]string, len(planned))
	for i, p := range planned {
		n[i] = p.Name
	}
	return joinNames(n)
}

// resumeIDShape is the shape of a vendor's resume id: it is only ever an
// argument after "--" or of --resume, and never starts with a dash.
var resumeIDShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,63}$`)

// stdoutLine is the fields of a JSON line of a child's stdout that name a
// resume id. Each line is decoded whole, so text inside a reply cannot pose
// as the id.
type stdoutLine struct {
	Type      string `json:"type"`
	SessionID string `json:"session_id"`
	ThreadID  string `json:"thread_id"`
	// agy's: the conversation and the turn's status.
	ConversationID string `json:"conversation_id"`
	Status         string `json:"status"`
}

func decodeLine(line []byte) (stdoutLine, bool) {
	var v stdoutLine
	return v, json.Unmarshal(line, &v) == nil
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

// OpenFile opens the file name of folder for reading, if it is a regular
// file. It never waits: a named pipe there opens at once and is refused, as
// any other file that is not a regular one is.
func OpenFile(folder *os.Root, name string) (*os.File, error) {
	f, err := folder.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return nil, errNotRegular
	}
	return f, nil
}

var errNotRegular = errors.New("harness: not a regular file")
