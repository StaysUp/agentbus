package api

// The settings routes: the settings database's state, the policy, and the instructions every turn gets, read and
// written through the settings store (settings.Store), so a cockpit or a
// script can show and change them. The saved agents are settings too, at
// /api/v0/agents (agents.go).
//
// Every write names the version it read, in If-Match, with the ETag a GET
// sent. A write by someone else in between makes another version, and the
// write is refused with 412 rather than undo theirs.
//
// The store records each change itself: the change and its settings.changed
// event are saved in one transaction of the settings database, and the event
// is stored in the record from there (RecordSettings).
//
// Only an API key or a Direct turn writes settings (run.ActAdmin): a Copy
// or Sandbox agent never changes its own brakes (O2.3, limit 3). Its turn
// token may read them (route.at atNothing).

import (
	"encoding/json"
	"errors"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/run"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// SettingsInfo is the body of GET /api/v0/settings.
type SettingsInfo struct {
	Version       int64      `json:"version" doc:"The settings version: it moves up by one with every change of the policy, the instructions or the saved agents. Each turn records the version it started under (settings_version on turn.started). Also the ETag."`
	Created       time.Time  `json:"created" doc:"When the settings database was made."`
	Changed       *time.Time `json:"changed,omitempty" doc:"When the settings last changed. Absent when they never did."`
	Imported      *time.Time `json:"imported,omitempty" doc:"When a release before 0.7.1 imported the settings files of 0.4 and before into the database. Absent when no import ran: 0.7.1 and later import nothing."`
	ImportedFiles []string   `json:"imported_files" doc:"The files that import read: permissions.toml, instructions.md and agents.json, those that were there. Empty when no import ran."`
}

// settingsDB is a store that keeps a settings database: control's.
type settingsDB interface {
	Info() (settings.Info, error)
}

// SettingsEvent is the settings.changed event of a change.
func SettingsEvent(c settings.Change) event.Event {
	e := event.Event{ID: c.ID, Kind: event.SettingsChanged, Time: c.Time.UTC(), Setting: c.Setting,
		Keys: c.Keys, File: c.File, SettingsVersion: c.Version}
	// Who made it, stored with the change (settings.Acting). A by that does
	// not read as one names nobody, as AgentBus's own changes do.
	if len(c.By) > 0 {
		var by event.By
		if json.Unmarshal(c.By, &by) == nil && by.Kind != "" {
			e.By = &by
		}
	}
	// The package an agent was made from, on its create only.
	if len(c.Package) > 0 {
		var from event.PackageRef
		if json.Unmarshal(c.Package, &from) == nil && from.Package != "" {
			e.Package = &from
		}
	}
	return e
}

// actorOf is who r acts as, as the record's by in JSON, for a settings
// change it makes (settings.As): the person through the key control named,
// or the agent's turn.
func actorOf(r *http.Request) json.RawMessage {
	b, _ := json.Marshal(jobs.EventBy(askedBy(r)))
	return b
}

// RecordSettings is the settings database's sink (settings.DB.SetSink): it
// stores a change's event in the record once, however often it is handed
// the same change.
func RecordSettings(st *store.Store) func(settings.Change) error {
	return func(c settings.Change) error {
		_, err := st.AppendOnce(SettingsEvent(c))
		return err
	}
}

// MaxSettingsBody bounds a settings write: 64 KiB of instructions, escaped as
// JSON.
const MaxSettingsBody = 512 << 10

// PolicyBody is the body PUT and PATCH /api/v0/settings/permissions take: the
// keys of PolicyAnswer, none of them required, so a client may send back what
// it read. A key left out takes its default in a PUT and keeps what it holds
// in a PATCH; not_applying is ignored. The reply is PolicyAnswer, where every
// value is filled.
type PolicyBody PolicyAnswer

// InstructionsBody is the body of GET and PUT /api/v0/settings/instructions.
type InstructionsBody struct {
	Text string `json:"text" doc:"The text every turn gets as an instruction of its agent's own, before {session} becomes the turn's session id. At most 64 KiB of UTF-8, with no NUL. Empty gives no instructions."`
}

var (
	settingsBroken   = fail(http.StatusServiceUnavailable, "What is stored cannot be used: error says why. ETag is the version of what is there, so a PUT can replace it.")
	settingsChanged  = fail(http.StatusPreconditionFailed, "The setting changed since the version in If-Match was read, perhaps by hand. GET it again and apply your change to what is there now.")
	settingsNoMatch  = fail(http.StatusPreconditionRequired, "If-Match is missing.")
	settingsReadOnly = fail(http.StatusConflict, "This service keeps no settings of its own: a runner's are the server's. Change them on the server.")
	noSettings       = fail(http.StatusNotFound, "This service has no settings store.")
)

const versionDoc = "Send If-Match with the ETag of your GET, or * to replace whatever is there. "

// ruleCheckDoc says how a write checks the entries it adds.
const ruleCheckDoc = "An entry of allow, ask or forbid that no agent can apply is refused, with a reason that names the entry, the agents and why: " +
	"a tool:<name> that is neither an AgentBus tool nor a tool rule an agent follows (tool:edit; Claude Code's own names, such as tool:Write, are not ones), " +
	"an ask on a tool no agent can hold for a person (ask tool:edit: every agent would turn edits off, as forbid does), " +
	"or a command the guard reads as other words (a chain such as a && b, quotes, FOO=1 or time in front, a variable). " +
	"An entry already in the same list of the stored policy is kept, never refused, and GET lists it in not_applying. "

var settingsRoutes = []route{
	{method: "GET", path: "/api/v0/settings", op: "getSettings", level: policy.Read, action: run.ActRead,
		at:      atNothing,
		tag:     "Settings",
		summary: "Read the settings' state",
		doc: "The settings database's state: the settings version, when the settings last changed, " +
			"and what an older release's one-time import of the settings files read.\n\n" +
			"Control keeps the settings in settings.db in its data folder, reached only through this API. The defaults are in the code; " +
			"the database holds only what the person changed. When a build changes a default, every person who never set that key takes the new one, " +
			"and the release notes say so. A key a build retires is refused like any unknown key. " +
			"No release since 0.7.1 copies the data folder, imports the files of 0.4, or writes old defaults: upgrade from a release older than 0.7.0 through 0.7.0 first.\n\nETag and Settings-Version are the settings version.",
		replies:   []reply{ok(200, SettingsInfo{}, "The settings' state."), noSettings, fail(http.StatusInternalServerError, "The settings could not be read.")},
		versioned: true,
		serve:     plain((*API).getSettings)},
	{method: "GET", path: "/api/v0/settings/permissions", op: "getPermissions", level: policy.Read, action: run.ActRead,
		at:      atNothing,
		tag:     "Settings",
		summary: "Read the policy",
		doc: "The policy: what a turn may do without a person to ask, the limits on work agents ask for, what a turn token may call, " +
			"and the history budget own replay keeps each turn's history within (context.history_budget). " +
			"Every value is filled: a key the person never changed reads as its default. Folders are as written, ~ and all: " +
			"they name folders on the machine that runs the turn. " +
			"not_applying lists each entry of allow, ask and forbid that no agent applies, with why: one saved before such entries were refused, " +
			"or a tool rule whose AgentBus tool has gone. AgentBus keeps it as it is and never removes it.\n\n" +
			"ETag is the policy's version: send it back in If-Match to change it. " +
			"Settings-Version is the settings version this policy belongs to: compare it to order two answers.",
		replies:   []reply{ok(200, PolicyAnswer{}, "The policy, and its entries that apply to no agent."), settingsBroken, noSettings},
		versioned: true,
		serve:     plain((*API).getPermissions)},
	{method: "PUT", path: "/api/v0/settings/permissions", op: "putPermissions", level: policy.Permissions, action: run.ActAdmin,
		tag:     "Settings",
		summary: "Change the policy",
		doc: "Replace the policy whole. A key left out takes its default. The next turn runs under it: a turn that runs keeps the rules it took when it started, for its commands, its tools and its calls to this API.\n\n" +
			versionDoc + "The settings database keeps only the keys whose value differs from the defaults. " +
			"The change and its settings.changed event, which names the keys that changed and never their values, are saved together. " +
			"A PUT that changes nothing makes no event and no new settings version: its Settings-Version is the current one. " +
			"A folder is checked for shape here, and for being there when a turn runs. " + ruleCheckDoc +
			"A body from an older client that holds sandbox.read is read with that value as home_files, unless it sets home_files too. " +
			"Any other retired key in a body is left out and changes nothing: the old switches agent_api.tools, subagents and edit write no rule.",
		body: PolicyBody{},
		replies: []reply{ok(200, PolicyAnswer{}, "The policy, as stored."),
			fail(http.StatusBadRequest, "A value is refused, or an entry no agent applies; error names the key or each entry, the agents and why."), settingsReadOnly, settingsChanged, settingsNoMatch, noSettings,
			fail(http.StatusInternalServerError, "The setting could not be written.")},
		versioned: true,
		serve:     plain((*API).putPermissions)},
	{method: "PATCH", path: "/api/v0/settings/permissions", op: "patchPermissions", level: policy.Permissions, action: run.ActAdmin,
		tag:     "Settings",
		summary: "Change some policy keys",
		doc: "Change only the keys the body holds, as nested JSON such as {\"limits\":{\"max_cost_usd_per_tree\":5}}. A key left out keeps what it holds now. " +
			"Each key sent is kept as the person's own, even when its value is the default, so a later build that changes that default keeps it. " +
			"This is how the cockpit's Settings saves: only what the person changed, never a full copy with the defaults filled in. " +
			"A key sent as null is no change: a key cannot be returned to the default here; PUT replaces the policy whole.\n\n" +
			versionDoc + "The change and its settings.changed event, which names the keys sent whose stored value changed, are saved together. " +
			"A PATCH that changes nothing makes no event and answers the current Settings-Version. A stored policy that cannot be used is refused here: replace it with PUT. " + ruleCheckDoc,
		body: PolicyBody{},
		replies: []reply{ok(200, PolicyAnswer{}, "The policy, as stored, every value filled."),
			fail(http.StatusBadRequest, "A value is refused, or an entry no agent applies; error names the key or each entry, the agents and why."), settingsReadOnly, settingsChanged, settingsNoMatch, noSettings,
			fail(http.StatusInternalServerError, "The setting could not be written.")},
		versioned: true,
		serve:     plain((*API).patchPermissions)},
	{method: "GET", path: "/api/v0/settings/instructions", op: "getInstructions", level: policy.Read, action: run.ActRead,
		at:      atNothing,
		tag:     "Settings",
		summary: "Read the instructions",
		doc: "The text every turn gets as an instruction of its agent's own (Claude Code's --append-system-prompt, codex's developer_instructions). " +
			"The default text until the person changes it.\n\nETag is its version, as for the policy. " +
			"Settings-Version is the settings version this text belongs to: compare it to order two answers.",
		replies:   []reply{ok(200, InstructionsBody{}, "The instructions."), settingsBroken, noSettings},
		versioned: true,
		serve:     plain((*API).getInstructions)},
	{method: "PUT", path: "/api/v0/settings/instructions", op: "putInstructions", level: policy.Permissions, action: run.ActAdmin,
		tag:     "Settings",
		summary: "Change the instructions",
		doc: "Replace the instructions. The next turn gets them. Keep them the same across a session's turns where you can: " +
			"own replay and the vendor's prompt cache rely on it.\n\n" + versionDoc +
			"The change and its settings.changed event (keys: text, never the text itself) are saved together. " +
			"A PUT that changes nothing makes no event and answers the current Settings-Version.",
		body: InstructionsBody{},
		replies: []reply{ok(200, InstructionsBody{}, "The instructions, as stored."),
			fail(http.StatusBadRequest, "The text is refused; error says why."), settingsReadOnly, settingsChanged, settingsNoMatch, noSettings,
			fail(http.StatusInternalServerError, "The setting could not be written.")},
		versioned: true,
		serve:     plain((*API).putInstructions)},
}

// SettingsVersionHeader carries the settings version an answer's value
// belongs to. A header, not a body field, so the bodies stay the shapes a
// write sends back, as ETag does for the setting's own version.
const SettingsVersionHeader = "Settings-Version"

// settingsExposed are the headers a page on another origin may read from a
// settings answer.
const settingsExposed = "ETag, " + SettingsVersionHeader

// settingsVersionDoc says what SettingsVersionHeader holds, in the spec.
const settingsVersionDoc = "The settings version the value in this answer belongs to, read with it in one transaction: " +
	"it moves up by one with every change of the policy, the instructions or the saved agents, so of two answers the one with the higher number is newer. " +
	"ETag says only whether a value differs. A write that changes nothing answers the current settings version. " +
	"Absent when the service keeps no settings version."

// setVersion sends v as the ETag.
func setVersion(w http.ResponseWriter, v settings.Version) {
	if v != "" {
		w.Header().Set("ETag", strconv.Quote(string(v)))
		// A page on another origin reads it only when it is exposed.
		w.Header().Set("Access-Control-Expose-Headers", settingsExposed)
	}
}

// setRevision sends the settings version rev in SettingsVersionHeader, when
// the store keeps one.
func setRevision(w http.ResponseWriter, rev int64) {
	if rev != settings.NoRevision {
		w.Header().Set(SettingsVersionHeader, strconv.FormatInt(rev, 10))
		w.Header().Set("Access-Control-Expose-Headers", settingsExposed)
	}
}

// ifMatch is the version a write names, and false when it names none.
// The version is an HTTP entity tag (RFC 9110, 8.8.3): the bytes between
// two double quotes, compared as written. Nothing in it is unescaped, so
// "\x31" is not "1", and a tag in other quotes ('1', `1`) names none.
func ifMatch(r *http.Request) (settings.Version, bool) {
	m := strings.TrimSpace(r.Header.Get("If-Match"))
	switch {
	case m == "":
		return "", false
	case m == "*":
		return settings.Any, true
	}
	if len(m) < 3 || m[0] != '"' || m[len(m)-1] != '"' {
		return "", false
	}
	v := m[1 : len(m)-1]
	for i := 0; i < len(v); i++ {
		// etagc: %x21 / %x23-7E / obs-text
		if c := v[i]; c < 0x21 || c == '"' || c == 0x7f {
			return "", false
		}
	}
	if v == string(settings.Any) {
		return "", false
	}
	return settings.Version(v), true
}

// settingsRead answers a read that failed.
func (a *API) settingsRead(w http.ResponseWriter, err error) {
	var se *settings.Error
	if errors.As(err, &se) {
		setVersion(w, se.Version)
		writeError(w, http.StatusServiceUnavailable, se.Error())
		return
	}
	a.internal(w)
}

// settingsWrite answers a write that failed.
func (a *API) settingsWrite(w http.ResponseWriter, err error) {
	if writeRevoked(w, err) {
		return
	}
	var inv *settings.Invalid
	switch {
	case errors.As(err, &inv):
		writeError(w, http.StatusBadRequest, inv.Why)
	case errors.Is(err, settings.ErrChanged):
		writeError(w, http.StatusPreconditionFailed, "the setting changed since the version in If-Match was read, perhaps by hand; GET it again and apply your change to what is there now")
	case errors.Is(err, settings.ErrReadOnly):
		writeError(w, http.StatusConflict, "this service keeps no settings of its own: a runner's are the server's; change them on the server")
	default:
		writeError(w, http.StatusInternalServerError, "the setting could not be written")
	}
}

// matched is the If-Match of a write, or false once it has answered.
func (a *API) matched(w http.ResponseWriter, r *http.Request) (settings.Version, bool) {
	if a.cfg.Settings == nil {
		writeError(w, http.StatusNotFound, "this service has no settings store")
		return "", false
	}
	v, ok := ifMatch(r)
	if !ok {
		writeError(w, http.StatusPreconditionRequired, "send If-Match with the ETag of your GET, or * to replace whatever is there")
	}
	return v, ok
}

// GET /api/v0/settings/permissions
func (a *API) getPermissions(w http.ResponseWriter, _ *http.Request) {
	if a.cfg.Settings == nil {
		writeError(w, http.StatusNotFound, "this service has no settings store")
		return
	}
	p, v, rev, err := settings.PolicyAt(a.cfg.Settings)
	if err != nil {
		a.settingsRead(w, err)
		return
	}
	setVersion(w, v)
	setRevision(w, rev)
	writeJSON(w, http.StatusOK, a.policyAnswer(p))
}

// PUT /api/v0/settings/permissions
func (a *API) putPermissions(w http.ResponseWriter, r *http.Request) {
	match, ok := a.matched(w, r)
	if !ok {
		return
	}
	b, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "the body could not be read")
		return
	}
	p, err := settings.DecodePolicy(withoutAnswerOnly(b))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if a.refuseUnapplied(w, p) {
		return
	}
	var v settings.Version
	var rev int64
	err = a.withLive(r, func() error {
		var err error
		p, v, rev, err = settings.SetPolicyAt(settings.As(a.cfg.Settings, actorOf(r)), p, match)
		return err
	})
	if err != nil {
		a.settingsWrite(w, err)
		return
	}
	setVersion(w, v)
	setRevision(w, rev)
	writeJSON(w, http.StatusOK, a.policyAnswer(p))
}

// PATCH /api/v0/settings/permissions
func (a *API) patchPermissions(w http.ResponseWriter, r *http.Request) {
	match, ok := a.matched(w, r)
	if !ok {
		return
	}
	b, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "the body could not be read")
		return
	}
	change, err := settings.DecodePolicyChange(withoutAnswerOnly(b))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if a.refuseUnapplied(w, change) {
		return
	}
	var p settings.Policy
	var v settings.Version
	var rev int64
	err = a.withLive(r, func() error {
		var err error
		p, v, rev, err = settings.ChangePolicyAt(settings.As(a.cfg.Settings, actorOf(r)), change, match)
		return err
	})
	if err != nil {
		a.settingsWrite(w, err)
		return
	}
	setVersion(w, v)
	setRevision(w, rev)
	writeJSON(w, http.StatusOK, a.policyAnswer(p))
}

// GET /api/v0/settings/instructions
func (a *API) getInstructions(w http.ResponseWriter, _ *http.Request) {
	if a.cfg.Settings == nil {
		writeError(w, http.StatusNotFound, "this service has no settings store")
		return
	}
	text, v, rev, err := settings.InstructionsAt(a.cfg.Settings)
	if err != nil {
		a.settingsRead(w, err)
		return
	}
	setVersion(w, v)
	setRevision(w, rev)
	writeJSON(w, http.StatusOK, InstructionsBody{Text: text})
}

// PUT /api/v0/settings/instructions
func (a *API) putInstructions(w http.ResponseWriter, r *http.Request) {
	match, ok := a.matched(w, r)
	if !ok {
		return
	}
	var body InstructionsBody
	if !decodeObject(r, &body) {
		writeError(w, http.StatusBadRequest, "the body must be one JSON object with text")
		return
	}
	var v settings.Version
	var rev int64
	err := a.withLive(r, func() error {
		var err error
		v, rev, err = settings.SetInstructionsAt(settings.As(a.cfg.Settings, actorOf(r)), body.Text, match)
		return err
	})
	if err != nil {
		a.settingsWrite(w, err)
		return
	}
	setVersion(w, v)
	setRevision(w, rev)
	writeJSON(w, http.StatusOK, body)
}

// settingsInfo is the body of GET /api/v0/settings.
func settingsInfo(in settings.Info) SettingsInfo {
	out := SettingsInfo{Version: in.Version, Created: in.Created.UTC(), ImportedFiles: append([]string{}, in.Files...)}
	if !in.Changed.IsZero() {
		t := in.Changed.UTC()
		out.Changed = &t
	}
	if !in.Imported.IsZero() {
		t := in.Imported.UTC()
		out.Imported = &t
	}
	return out
}

// GET /api/v0/settings
func (a *API) getSettings(w http.ResponseWriter, _ *http.Request) {
	db, ok := a.cfg.Settings.(settingsDB)
	if !ok {
		writeError(w, http.StatusNotFound, "this service keeps no settings database: a runner's settings are the server's")
		return
	}
	in, err := db.Info()
	if err != nil {
		a.internal(w)
		return
	}
	setVersion(w, settings.Version(strconv.FormatInt(in.Version, 10)))
	setRevision(w, in.Version)
	writeJSON(w, http.StatusOK, settingsInfo(in))
}
