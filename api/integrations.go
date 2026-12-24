package api

// /api/v0/integrations: the integrations block (package integration). An
// integration is another service a turn reaches through the tools edge on
// control, with a secret control adds and the turn never holds. Adding one
// is an ordinary line of the caller's key, createIntegration on
// Integration::<name>: by saving its package's secret (savedSecret), or from a
// package (from) or from its fields.
//
// Its MCP tools are served as <integration>_<tool> beside AgentBus's own
// (run kind integration). Its HTTP form, a request/response API, is passed
// through at /api/v0/integrations/{id}/http/{path}. Its git form is passed
// through at /api/v0/integrations/{id}/git/{path}, streamed and unread
// (integrationgit.go). No integration gets an adapter of its own.
//
// Who may call them: policy only; the integration holds no list of agents.
// STOPGAP until policy on keys lands: the turn's rules by tool name decide,
// the same allow/ask/forbid every AgentBus tool is decided by
// (gateway.DecideTool). A tool is listed to a turn whose rules allow it by
// name; a call is decided by the gate as any tool call is: allow runs, ask is
// held for a person, forbid is refused. The same names decide the HTTP
// form's paths (<integration>_<path name>) and the git form's reads and
// pushes (<integration>_git_read, <integration>_git_push).
//
// Each call that leaves is recorded integration.requested before it leaves
// and integration.completed once answered: who called, names, kind, the
// repository where there is one, secret name and version, status, time and
// size, never a header, an input or an answer.

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/integration"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/packages"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/toolreg"
)

// IntegrationList is GET /api/v0/integrations.
type IntegrationList struct {
	Integrations []IntegrationView    `json:"integrations" doc:"Every integration control keeps, by name, each with whether it is ready."`
	Packages     []IntegrationPackage `json:"packages" doc:"The integration packages not added yet: one for each integration a person can add. A package leaves this list once its integration is in integrations."`
}

// IntegrationState is whether an integration is ready.
type IntegrationState struct {
	Ready     bool   `json:"ready" doc:"Its calls can go: its secret is set, and the last answer that says so, in the record, shows the service took it. That is the read of its tools when it was added or its secret was set, or any call since. With an MCP server and no such answer yet, it is not ready, and why says it has not been checked. One with no MCP server has nothing to check it with, so it is ready until a call shows otherwise."`
	Why       string `json:"why,omitempty" doc:"When not ready: why, in words for the person, such as that the service refused the token (401), could not be reached or has not been checked yet. A Copy or Sandbox turn, which may not know which secrets are set, reads the same words whatever the reason."`
	SecretSet *bool  `json:"secret_set,omitempty" doc:"Its secret is saved. Absent when it takes none, and for a Copy or Sandbox turn, which may not know which secrets are set."`
}

// IntegrationPackage is one integration a person can add.
type IntegrationPackage struct {
	Package string `json:"package" doc:"The package's name, and the name its integration will have, such as github."`
	Version int    `json:"version" doc:"Its version."`
	Title   string `json:"title" doc:"What a person calls it, such as GitHub."`
	Summary string `json:"summary" doc:"The first line of its description."`
	Secret  string `json:"secret,omitempty" doc:"The secret to save, such as integration/github: PUT /api/v0/secrets/<secret> adds the integration. With secret_set true and ready false, POST /api/v0/integrations {\"from\":{\"package\":...}} tries again with the secret kept. Absent: it takes none, and that POST adds it."`
	IntegrationState
}

// SecretIntegration is what saving an integration's secret did.
type SecretIntegration struct {
	Name  string   `json:"name" doc:"The integration's name, such as github."`
	Title string   `json:"title,omitempty" doc:"What a person calls it, such as GitHub."`
	Added bool     `json:"added" doc:"This save added the integration. false: it was kept already and now takes the new secret, or it was not added, and why says why."`
	Hosts []string `json:"hosts,omitempty" doc:"Each host this secret goes to, such as api.githubcopilot.com: at once, to read the service's tools, and on each call. Absent when no integration takes it."`
	IntegrationState
}

// IntegrationView is one integration as the API shows it.
type IntegrationView struct {
	integration.Record
	IntegrationState
	Remote   string   `json:"remote,omitempty" doc:"With a git form: the path its repositories are served at, such as /api/v0/integrations/github/git/. A turn joins it to control's address in its environment, $AGENTBUS_URL, which its runner handed it: never plain http to a host off the runner's machine. A git remote is $AGENTBUS_URL<remote><owner>/<repo>.git, sent with the turn's own token ($AGENTBUS_TOKEN) as a bearer token. Control passes git's bytes on to the service, with the integration's secret added."`
	Unlisted []string `json:"unlisted,omitempty" doc:"On the add's answer: the tools the package names that the server did not list when the integration was added. They are not served."`
	Refused  []string `json:"refused,omitempty" doc:"On the add's answer: the tools the server listed with a description or input schema that holds a credential AgentBus knows, such as the integration's own secret. They are not kept and not served: a schema with a part hidden would no longer say what the tool takes, and a server that hands out the secret in its tools is not trusted with them."`
}

// IntegrationRequest is the body of POST /api/v0/integrations.
type IntegrationRequest struct {
	From  *IntegrationFrom           `json:"from,omitempty" doc:"Make it from this integration package (GET /api/v0/packages?kind=integration). Send from or the fields, not both."`
	With  map[string]json.RawMessage `json:"with,omitempty" doc:"With from: the package's inputs by name, each a string, such as mcp_endpoint. Needed only to change a default."`
	Value *string                    `json:"value,omitempty" doc:"The integration's secret itself, for an integration at any address but its package's own: one added from its fields, or from a package with with changing an address. Required there, unless the service takes none: a secret kept already is never sent to an address the one who set it did not choose. It is saved as integration/<name> with the add, or not at all. One line of 16 to 512 characters, as PUT /api/v0/secrets/{kind}/{name} takes it, and never shown, logged or recorded."`
	integration.Input
}

// IntegrationFrom names the package an integration is made from.
type IntegrationFrom struct {
	Package string `json:"package" doc:"The name of an integration package, as GET /api/v0/packages?kind=integration lists it."`
}

const (
	noIntegrations    = "this service keeps no integrations: it is not control"
	noIntegration     = "no such integration"
	integrationAuthor = "Adding one is createIntegration and removing one removeIntegration, both at permissions, on Integration::<name>: an ordinary line of the caller's key decides, for a turn as for an API key. A Copy or Sandbox turn holds no permissions."
	integrationDoc    = "An integration is another service an agent reaches through AgentBus's tools edge on control: its MCP server's tools, served as <integration>_<tool> beside AgentBus's own, and optionally paths of an HTTP API, and its git repositories for git itself, passed through as they are. " +
		"An integration is a package plus a secret: saving the secret integration/<package> (PUT /api/v0/secrets/integration/<package>) adds the package's integration. What it may reach is the service's to say, by the token's own rights: AgentBus copies none of that. Control adds the secret to each call: AgentBus gives it to no turn, and writes it to no event, log or file but its secret store. The service holds it too, and one that handed it back in a changed form would not be caught. Git's answers are passed on unread: a service that wrote the token into its own git answer would hand it to the turn. So add only a service you trust with it. " +
		"Who may call each tool is the rules', by its name (allow, ask and forbid in the settings, such as tool:github_create_pull_request), never the integration's: it holds no list of agents. A turn lists only the tools its rules allow; a call is decided as any tool's: allow runs, ask is held for a person, forbid is refused. " +
		"Each call is recorded as integration.requested before it leaves and integration.completed once answered: who called, names, kind, the repository where there is one, the secret's name and version, status, time and size. "
)

var (
	integrationMissing = fail(http.StatusNotFound, noIntegrations+", or no integration has that name.")
	integrationRoutes  = []route{
		{method: "GET", path: "/api/v0/integrations", op: "listIntegrations", level: policy.Read, in: inNone,
			at:      atNothing,
			tag:     "Settings",
			summary: "List integrations",
			doc:     "The integrations control keeps, each with its tools and their kinds, its http form's paths, the name of its secret (never its value), the package it was made from, and whether it is ready or why not. packages are the ones not added yet, each with the secret to save, whether it is saved, and why it is not ready. " + integrationDoc + "No body is read.",
			replies: []reply{ok(200, IntegrationList{}, "The integrations."), badRequest, fail(404, noIntegrations)},
			serve:   plain((*API).listIntegrations)},
		{method: "GET", path: "/api/v0/integrations/{id}", op: "getIntegration", level: policy.Read, in: inNone,
			at: atNothing, idDoc: "An integration's name, such as github. Another shape gets 404.",
			tag:     "Settings",
			summary: "Read an integration",
			doc:     "One integration, with remote, when it has a git form: the path its git repositories are served at, which a turn joins to $AGENTBUS_URL. No body is read.",
			replies: []reply{ok(200, IntegrationView{}, "The integration."), badRequest, integrationMissing},
			serve:   (*API).getIntegration},
		{method: "POST", path: "/api/v0/integrations", op: "createIntegration", level: policy.Permissions, in: inNone, res: policy.Integration,
			tag:     "Settings",
			summary: "Add an integration",
			doc: "Add an integration, from a package (from) or from its fields (name, title, mcp, http, git). Saving a package's secret adds it already (PUT /api/v0/secrets/integration/<package>): this is for a secret that is kept, when the service could not be reached or refused it then, for a package that needs none, and for a service at another address. " + integrationDoc +
				"A kept secret goes to its package's own addresses only. Added from its fields, or with an input that changes an address, the integration takes its secret from value in this request, and never a kept one: whoever chooses the address has the secret already. Then the caller's policy must allow setSecret too, as for PUT /api/v0/secrets/{kind}/{name}. The service's tools are read with it first; the secret and the integration are then saved and recorded in one step, or neither is. A secret of that name kept already is never replaced: 409. An integration added from its fields cannot take a package's name. " +
				"The integration is bound to the version of its secret kept when it is added (secret_version), and each call takes that version only, so a call started before the integration was removed and added again, or before its secret was set again, is refused and sends nothing. Setting the secret again while the integration is kept binds it to the new one. " +
				"With an MCP server, control reads its tools/list once, with the secret, for 30 seconds at most, and keeps each listed tool's description and inputs. A tool the package names that the server does not list is not served, and unlisted names it. " +
				"A name already kept, or a tool name another tool has, gets 409. The add is recorded as integration.added before the reply. " + integrationAuthor,
			body: IntegrationRequest{},
			replies: []reply{ok(201, IntegrationView{}, "Added."), badRequest, fail(404, noIntegrations),
				fail(http.StatusConflict, "An integration of that name is kept, a tool has one of its names, a package has its name, or its secret is not set, or is kept already when value was sent; error says which."),
				fail(http.StatusBadGateway, "The integration's service refused the token (401) or the request (403), could not be reached, or answered in a way AgentBus does not read; error says which, in fixed words. Nothing was added."), storeFailed},
			serve: plain((*API).createIntegration)},
		{method: "DELETE", path: "/api/v0/integrations/{id}", op: "removeIntegration", level: policy.Permissions, in: inNone, res: policy.Integration,
			idDoc:   "An integration's name, such as github. Another shape gets 404.",
			tag:     "Settings",
			summary: "Remove an integration",
			doc:     "Remove an integration: its tools and paths are served no more, and its secret, integration/<name>, is removed with it. One that takes no secret leaves a secret of that name as it is. An integration is changed by removing it and adding it again, so a change of its endpoint or host always needs the secret set again: the secret is never sent to a host it was not set for. Recorded as integration.removed, and the secret's removal as secret.changed, before the reply. No body is read. " + integrationAuthor,
			replies: []reply{{status: 204, doc: "Removed.", empty: true}, badRequest, integrationMissing, storeFailed},
			serve:   (*API).removeIntegration},
	}
	// integrationHTTPDoc says what the pass-through does, for its two
	// routes.
	integrationHTTPDoc = "A path of the integration's http form, a request/response API, passed through to its service as it is, with the integration's secret added by control. Never git's smart HTTP: that is the git form (/api/v0/integrations/{id}/git/{path}). " +
		"Send the turn's own token as a bearer token. Only the paths the integration lists are passed, each decided by the rules as a tool named <integration>_<path name>: allow passes it, ask holds it for a person, forbid refuses it. " +
		"Only the request's Content-Type, Accept and Content-Encoding go on. Of the answer only a Content-Type of application/json or text/plain comes back, with Cache-Control: no-cache; the answer is read whole and passes the redactor, and one that holds what looks like a credential, or is git's own, gets 502; a non-2xx answer gets its status with fixed words, which say when the service refused the token (401) or the request (403), never the service's body. " +
		"Recorded as integration.requested and integration.completed. The body is at most 256 MiB."
	integrationHTTPReplies = []reply{{status: 200, doc: "The service's answer, passed through.", raw: true}, badRequest,
		fail(http.StatusForbidden, "The rules refuse the path, a person refused it, or the token may not call it."),
		fail(http.StatusNotFound, "No such integration, or it passes no such path."),
		fail(http.StatusBadGateway, "The secret is not set, or the service could not be reached; error says which.")}
	integrationHTTPRoutes = []route{
		{method: "GET", path: "/api/v0/integrations/{id}/http/{path}", op: "integrationGet", level: policy.Read, in: inNone, perCall: true,
			at: atBody, toolsSwitch: true, idDoc: "An integration's name, such as github. Another shape gets 404.",
			tag: "Service", summary: "Pass GET through an integration", doc: integrationHTTPDoc,
			replies: integrationHTTPReplies, serve: (*API).integrationHTTP},
		{method: "POST", path: "/api/v0/integrations/{id}/http/{path}", op: "integrationPost", level: policy.Read, in: inNone, perCall: true,
			at: atBody, toolsSwitch: true, idDoc: "An integration's name, such as github. Another shape gets 404.",
			tag: "Service", summary: "Pass POST through an integration", doc: integrationHTTPDoc,
			body: map[string]any{}, bodyOpt: true,
			replies: integrationHTTPReplies, serve: (*API).integrationHTTP},
		{method: "GET", path: "/api/v0/integrations/{id}/git/{path}", op: "integrationGitGet", level: policy.Read, in: inNone, perCall: true,
			at: atBody, toolsSwitch: true, idDoc: "An integration's name, such as github. Another shape gets 404.",
			tag: "Service", summary: "Read an integration's git repository", doc: integrationGitDoc,
			replies: integrationGitReplies, serve: (*API).integrationGit},
		{method: "POST", path: "/api/v0/integrations/{id}/git/{path}", op: "integrationGitPost", level: policy.Read, in: inNone, perCall: true,
			at: atBody, toolsSwitch: true, idDoc: "An integration's name, such as github. Another shape gets 404.",
			tag: "Service", summary: "Fetch or push a repository", doc: integrationGitDoc,
			body: map[string]any{}, bodyOpt: true,
			replies: integrationGitReplies, serve: (*API).integrationGit},
	}
)

// integrationPrefix is where the pass-through routes start.
const integrationPrefix = "/api/v0/integrations"

// isIntegrationHTTP says p is a pass-through path.
func isIntegrationHTTP(p string) bool {
	rest, ok := strings.CutPrefix(p, integrationPrefix+"/")
	if !ok {
		return false
	}
	_, after, ok := strings.Cut(rest, "/")
	return ok && strings.HasPrefix(after, "http/")
}

// isIntegrationGit says p is a git form's path.
func isIntegrationGit(p string) bool {
	rest, ok := strings.CutPrefix(p, integrationPrefix+"/")
	if !ok {
		return false
	}
	_, after, ok := strings.Cut(rest, "/")
	return ok && strings.HasPrefix(after, "git/")
}

// viewOf is rec, kept, as c sees it.
func (a *API) viewOf(c *caller, rec integration.Record) (IntegrationView, error) {
	st, err := a.keptState(c, rec)
	v := IntegrationView{Record: rec, IntegrationState: st}
	if !seesSecrets(c) {
		v.SecretVersion = "" // it changes with every set of the secret
	}
	if rec.Git != nil {
		// A path, which a turn joins to control's address as its runner
		// handed it (harness.URLEnv, AGENTBUS_URL): which address that is,
		// the runner knows and control does not (his answer, 2026-12-21).
		// The runner never hands a turn plain http to a host off its
		// machine (run.TurnURL).
		v.Remote = integrationPrefix + "/" + rec.Name + "/git/"
	}
	return v, err
}

// notReady is all a caller who may not know which secrets are set reads of
// why an integration is not ready: the same words for every reason, since a
// reason tells whether its secret is set.
const notReady = "it is not ready; the person can see why in AgentBus"

// unchecked is an integration whose service has given no answer, in the
// record, to a call with the secret it now takes.
const unchecked = "it has not been checked yet: the record holds no answer of its service to a call with what it uses now; the next call through it says"

// keptState says whether rec, kept, is ready, as c may know it.
func (a *API) keptState(c *caller, rec integration.Record) (IntegrationState, error) {
	st, err := a.stateOf(c, rec)
	if !st.Ready && !seesSecrets(c) {
		st.Why = notReady
	}
	return st, err
}

// stateOf says whether rec, kept, is ready: its secret can be used, and
// the last call that says so was taken by the service. That call is read
// from the record, so it holds across a restart, and the next call the
// service takes, or refuses the token of, changes it. With an MCP server,
// whose tools are read as it is added or its secret is set, no such call is
// not ready; without one there is nothing to check it with.
func (a *API) stateOf(c *caller, rec integration.Record) (IntegrationState, error) {
	st := IntegrationState{}
	if rec.Secret != "" && seesSecrets(c) {
		n, err := credentials.ParseName(rec.Secret)
		if err == nil && a.cfg.Secrets != nil {
			s, err := a.cfg.Secrets.Status(n)
			if err != nil {
				return st, err
			}
			st.SecretSet = shown(s.Set)
		}
	}
	if err := a.edge().Usable(rec); err != nil {
		st.Why = err.Error() // a *integration.Refused: fixed words
		return st, nil
	}
	why, answered, err := a.lastRefusal(rec)
	if err == nil && !answered && rec.MCP != nil {
		why = unchecked
	}
	st.Ready, st.Why = err == nil && why == "", why
	return st, err
}

// lastRefusal is why the last call of rec with its secret says the service
// is not ready, or "": the read of its tools failed, or it refused the token.
// found is false when the record holds no call that says either way.
func (a *API) lastRefusal(rec integration.Record) (why string, found bool, err error) {
	e, found, err := a.cfg.Store.LastIntegrationCall(rec.Name, rec.SecretVersion)
	if err != nil || !found {
		return "", false, err
	}
	if e.ToolName == integration.ListToolsName || e.Status == http.StatusUnauthorized {
		why = e.Error
	}
	return why, true, nil
}

// addable are the integration packages with no integration kept of their
// name, as c sees them.
func (a *API) addable(c *caller) ([]IntegrationPackage, error) {
	out := []IntegrationPackage{}
	for _, p := range a.cfg.Packages.List(packages.KindIntegration) {
		if _, kept := a.cfg.Integrations.Get(p.Package); kept {
			continue
		}
		row := IntegrationPackage{Package: p.Package, Version: p.Version, Title: p.Title, Summary: p.FirstLine()}
		rec, err := a.recordFrom(p, nil)
		if err != nil {
			row.Secret = "integration/" + p.Package
			row.Why = "its package needs more than a secret: " + err.Error()
			out = append(out, row)
			continue
		}
		row.Secret = rec.Secret
		row.Why = "it is not added"
		if seesSecrets(c) {
			bound, err := a.edge().Bind(rec)
			if rec.Secret != "" {
				row.SecretSet = shown(err == nil)
			}
			if err != nil {
				row.Why = err.Error() // a *integration.Refused: fixed words
			} else if why, _, err := a.lastRefusal(bound); err != nil {
				return nil, err
			} else if why != "" {
				row.Why = why
			}
		}
		out = append(out, row)
	}
	return out, nil
}

// seesSecrets says c may know which secrets are set: one whose policy lets it
// list them (GET /api/v0/secrets), so a Copy or Sandbox turn is not told here
// either.
func seesSecrets(c *caller) bool { return c.Decide(policy.Ask{Action: "listSecrets"}).Allow }

func shown(b bool) *bool { return &b }

func (a *API) listIntegrations(w http.ResponseWriter, r *http.Request) {
	if !noBody(w, r) {
		return
	}
	if a.cfg.Integrations == nil {
		writeError(w, http.StatusNotFound, noIntegrations)
		return
	}
	out := IntegrationList{Integrations: []IntegrationView{}}
	for _, rec := range a.cfg.Integrations.List() {
		v, err := a.viewOf(callerOf(r), rec)
		if err != nil {
			a.internal(w)
			return
		}
		out.Integrations = append(out.Integrations, v)
	}
	var err error
	if out.Packages, err = a.addable(callerOf(r)); err != nil {
		a.internal(w)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) getIntegration(w http.ResponseWriter, r *http.Request, id string) {
	if !noBody(w, r) {
		return
	}
	rec, ok := a.cfg.Integrations.Get(id) // a nil store has none
	if !ok {
		writeError(w, http.StatusNotFound, noIntegration)
		return
	}
	v, err := a.viewOf(callerOf(r), rec)
	if err != nil {
		a.internal(w)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (a *API) createIntegration(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Integrations == nil {
		writeError(w, http.StatusNotFound, noIntegrations)
		return
	}
	var req IntegrationRequest
	if !decodeObject(r, &req) {
		writeError(w, http.StatusBadRequest, "the body must be one JSON object: from (with with), or name, title, mcp, http and git; and value where it takes a secret of its own")
		return
	}
	var value *credentials.Value
	if req.Value != nil {
		v, ok := readSecret(w, req.Value)
		if !ok {
			return
		}
		value = &v
	}
	in := req.Input
	var rec integration.Record
	var err error
	own := false // it is at its package's own addresses
	switch {
	case req.From != nil:
		if in.Name != "" || in.Title != "" || in.MCP != nil || in.HTTP != nil || in.Git != nil {
			writeError(w, http.StatusBadRequest, "send from, or the integration's fields, not both")
			return
		}
		p, ok := a.cfg.Packages.Get(packages.KindIntegration, req.From.Package)
		if !ok {
			writeError(w, http.StatusBadRequest, "from.package: no integration package named "+strconv.Quote(req.From.Package)+"; GET /api/v0/packages?kind=integration lists them")
			return
		}
		rec, err = a.recordFrom(p, req.With)
		def, derr := a.recordFrom(p, nil)
		own = derr == nil && slices.Equal(rec.Endpoints(), def.Endpoints())
	case req.With != nil:
		writeError(w, http.StatusBadRequest, "with goes with from")
		return
	default:
		rec, err = integration.Check(in)
		rec.Added = a.cfg.Now().UTC()
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !callerOf(r).decide(a, w, "createIntegration", policy.Named(policy.Integration, rec.Name)) {
		return
	}
	// A kept secret goes only where the one who set it could know it goes: to
	// its package's own addresses. Whoever names another has the secret, and
	// sends it (Codex review, 2026-12-24: createIntegration alone could point a
	// kept secret at any host).
	_, packaged := a.cfg.Packages.Get(packages.KindIntegration, rec.Name)
	switch {
	case req.From == nil && packaged:
		writeError(w, http.StatusConflict, "an integration package is named "+rec.Name+": add it from the package, or give this one another name")
		return
	case rec.Secret == "" && value != nil:
		writeError(w, http.StatusBadRequest, "value: this integration's service takes no secret (mcp.auth none)")
		return
	case rec.Secret != "" && !own && value == nil:
		writeError(w, http.StatusBadRequest, "value: is required, since this is not a package's own address: send the service's secret with the add. A secret kept already is not sent to an address its owner did not choose")
		return
	case value != nil && !callerOf(r).decide(a, w, "setSecret", ""):
		return
	}
	rec, listed, err := a.makeIntegration(r, rec, "", value)
	if a.integrationFailed(w, err) {
		return
	}
	v, err := a.viewOf(callerOf(r), rec)
	if err != nil {
		a.internal(w)
		return
	}
	v.Unlisted, v.Refused = listed.Missing, listed.Refused
	writeJSON(w, http.StatusCreated, v)
}

// notAdded is an integration that was not added, and why, in fixed words.
type notAdded struct {
	status    int
	lead, why string // what could not be done, then why; lead may be empty
}

func (e *notAdded) Error() string {
	if e.lead == "" {
		return e.why
	}
	return e.lead + ": " + e.why
}

// makeIntegration adds rec, checked and with no tool read yet: the one way
// an integration is made, by POST /api/v0/integrations and by saving a
// package's secret. It binds rec to its secret, reads the service's tools
// with it, and keeps rec. The caller has asked
// Decide about createIntegration on it. version, when set, is the only
// version of the secret it may take: a save's own, never one another save, a
// turn's perhaps, has put in its place since. value, when set, is the secret
// itself, sent with the add: none may be kept of its name, the tools are read
// with it from memory (credentials.Trial), and it is kept in the step that
// keeps rec, their events one write, so there is both or neither. Its error is
// a *notAdded or one integrationFailed answers.
func (a *API) makeIntegration(r *http.Request, rec integration.Record, version string, value *credentials.Value) (integration.Record, integration.Listed, error) {
	none := integration.Listed{}
	// Asked before anything is sent, and again as it is kept: a tool may be
	// added while the server is read.
	a.toolsMu.Lock()
	err := a.namesFree(rec)
	a.toolsMu.Unlock()
	if err != nil {
		return rec, none, err
	}
	// Bound to the version of the secret kept now: every call of this
	// integration takes that version only, so a call of one removed and
	// added again never takes the new secret to the old host (review 2 P1
	// 1). The add itself is checked against it again as it is kept.
	edge := a.edge()
	var secret credentials.Name
	if value != nil {
		if secret, err = credentials.ParseName(rec.Secret); err != nil {
			return rec, none, err
		}
		if a.cfg.Secrets == nil {
			return rec, none, &notAdded{status: http.StatusNotFound, why: noSecrets}
		}
		st, err := a.cfg.Secrets.Status(secret)
		if err != nil {
			return rec, none, err
		}
		if st.Set || st.Unusable {
			return rec, none, secretKept(secret)
		}
		if edge.Secrets, err = credentials.Try(secret, *value); err != nil {
			return rec, none, err
		}
	}
	rec, err = edge.Bind(rec)
	var ref *integration.Refused
	if errors.As(err, &ref) {
		return rec, none, &notAdded{http.StatusConflict, "the integration's secret cannot be used, so nothing was added", ref.Why}
	}
	if version != "" && rec.SecretVersion != version {
		return rec, none, errSecretMoved
	}
	listed := none
	if rec.MCP != nil {
		if listed, err = a.readTools(r, edge, rec); err != nil {
			return rec, none, err
		}
		rec = listed.Record
	}
	by := jobs.EventBy(askedBy(r))
	err = a.withLive(r, func() error {
		a.toolsMu.Lock()
		defer a.toolsMu.Unlock()
		if err := a.namesFree(rec); err != nil {
			return err
		}
		return a.cfg.Integrations.Add(rec, func(list []integration.Record) error {
			e := event.Event{ID: newEventID(), Kind: event.IntegrationAdded, Time: a.cfg.Now().UTC(), Integration: rec.Name, By: by}
			if rec.From != nil {
				e.Package = &event.PackageRef{Package: rec.From.Package, Version: rec.From.Version}
			}
			if value != nil {
				_, err := a.cfg.Secrets.Set(secret, *value, credentials.Write{By: actorOf(r), Expect: credentials.Expect{None: true}, Version: rec.SecretVersion,
					Record: func(c credentials.Change) error {
						return a.recordAll([]event.Event{SecretEvent(c), e}, "integration.added name=%s secret=%s", rec.Name, rec.Secret)
					}})
				if errors.Is(err, credentials.ErrChanged) {
					return secretKept(secret) // set while the tools were read
				}
				if err != nil {
					return err
				}
				a.syncIntegrations(list)
				return nil
			}
			// The secret still the one it was bound to: one set again
			// while it was being added is not taken (Bind).
			if now, err := a.edge().Bind(rec); err != nil || now.SecretVersion != rec.SecretVersion {
				return errSecretMoved
			}
			if err := a.recordAll([]event.Event{e}, "integration.added name=%s", rec.Name); err != nil {
				return err
			}
			a.syncIntegrations(list)
			return nil
		})
	})
	return rec, listed, err
}

// secretKept is an add that brought a secret whose name has one: which of the
// two the integration should have is not guessed, and neither is lost.
func secretKept(n credentials.Name) error {
	return &notAdded{status: http.StatusConflict, why: "a secret " + n.String() + " is kept already, so nothing was added; remove it first (DELETE /api/v0/secrets/" + n.String() + "), or give the integration another name"}
}

// recordAll records evs, each with its id and time, in one write: all of them or
// none. The line it logs is one for them all.
func (a *API) recordAll(evs []event.Event, format string, args ...any) error {
	if a.cfg.Logf != nil {
		a.cfg.Logf(format, args...)
	}
	_, err := a.cfg.Store.AppendOnceAll(evs)
	if err != nil && a.cfg.Logf != nil {
		a.cfg.Logf("store.error what=%s", evs[len(evs)-1].Kind)
	}
	return err
}

// namesFree is nil when rec may be kept: none of its name is, and nothing
// else has one of its names. The caller holds toolsMu.
func (a *API) namesFree(rec integration.Record) error {
	if _, kept := a.cfg.Integrations.Get(rec.Name); kept {
		return integration.ErrExists
	}
	for _, name := range rec.Names() {
		if a.registry.Taken(name) {
			return &notAdded{status: http.StatusConflict, why: "a tool named " + name + " is served already; an integration's tools need names of their own"}
		}
	}
	return nil
}

// readTools reads the tools rec's server lists, with its secret in edge, within
// outsideLimit: a service that never answers holds no save and no add. It is a
// call with the secret: recorded as one, requested before it leaves and
// completed once answered (review P2, 2026-12-21). Its error is a *notAdded,
// or the caller's key revoked.
func (a *API) readTools(r *http.Request, edge *integration.Edge, rec integration.Record) (integration.Listed, error) {
	ic := a.newIntegrationCall(r, callerOf(r), rec, integration.ListToolsName, integration.KindRead)
	if err := ic.requested(); err != nil {
		if errors.Is(err, queue.ErrTreeRevoked) {
			return integration.Listed{}, err
		}
		return integration.Listed{}, &notAdded{status: http.StatusInternalServerError, why: "the tools list could not be recorded, so it was not asked for; nothing was added"}
	}
	ctx, end := a.outside(r.Context())
	defer end()
	listed, err := edge.ListTools(ctx, rec)
	if err == nil {
		ic.completed(listed.Status, listed.Bytes, "")
		return listed, nil
	}
	out := &notAdded{http.StatusBadGateway, "the integration's tools could not be read, so nothing was added", callFailed}
	var ref *integration.Refused
	if errors.As(err, &ref) {
		out.why = ref.Why
		if ref.NotSent {
			out.status = http.StatusConflict
		}
	}
	ic.completed(listed.Status, listed.Bytes, out.why)
	return listed, out
}

// keepTools keeps and serves the tools of rec, just read from its server with
// a secret set again, if the integration kept is still that one at that
// version of its secret; a newer save's or add's tools are its own to keep.
// It takes the locks an add takes.
func (a *API) keepTools(r *http.Request, rec integration.Record) error {
	return a.withLive(r, func() error {
		a.toolsMu.Lock()
		defer a.toolsMu.Unlock()
		return a.cfg.Integrations.Refresh(rec, func(list []integration.Record) error {
			a.syncIntegrations(list)
			return nil
		})
	})
}

// callFailed is a call that failed with no words of the edge's own.
const callFailed = "the call through the integration failed"

// goesElsewhere refuses a new secret for the integration name when it is kept at
// an address that is not its package's own and hosts, the caller's word, does not
// name each host it would go to: whoever added it chose the address, and the one
// who sets the secret may not know (Codex review, 2026-12-24). nil when it may be
// set. The caller holds toolsMu.
func (a *API) goesElsewhere(name string, hosts []string) error {
	rec, kept := a.cfg.Integrations.Get(name)
	if !kept || rec.Secret == "" {
		return nil
	}
	if p, ok := a.cfg.Packages.Get(packages.KindIntegration, name); ok && rec.From != nil {
		if def, err := a.recordFrom(p, nil); err == nil && slices.Equal(rec.Endpoints(), def.Endpoints()) {
			return nil
		}
	}
	want := rec.Hosts()
	slices.Sort(want)
	sent := slices.Clone(hosts)
	slices.Sort(sent)
	if slices.Equal(want, slices.Compact(sent)) {
		return nil
	}
	return errors.New("the integration " + name + " is kept at an address that is not its package's own: this secret would go to " + strings.Join(want, ", ") +
		". Nothing was kept or sent. If you know the address, send hosts with it; if not, remove the integration (DELETE /api/v0/integrations/" + name + ")")
}

// savedSecret is what saving the secret integration/<name>, now kept at
// version, did for the integration of that name: nil when no integration and no
// package has it, so the secret is only a secret. With one kept, the save
// bound it to the new secret, and its service's tools are read again with it:
// that says whether it takes it, and the tools read are served from then on.
// A read that fails keeps the tools there were.
// With none, the package of that name makes it (makeIntegration). Whatever
// stops that, the secret stays, and the answer says why. Its error is the
// caller's key revoked, or the record or the store unread.
func (a *API) savedSecret(r *http.Request, name, version string) (*SecretIntegration, error) {
	c := callerOf(r)
	if rec, kept := a.cfg.Integrations.Get(name); kept {
		if rec.Secret == "" {
			return nil, nil // it takes none
		}
		var why error
		// Another save's secret is that save's to check.
		if rec.MCP != nil && rec.SecretVersion == version {
			var listed integration.Listed
			if listed, why = a.readTools(r, a.edge(), rec); errors.Is(why, queue.ErrTreeRevoked) {
				return nil, why
			}
			if why == nil {
				if err := a.keepTools(r, listed.Record); err != nil {
					return nil, err
				}
			}
		}
		return a.savedState(c, rec, false, why)
	}
	p, ok := a.cfg.Packages.Get(packages.KindIntegration, name)
	if !ok || a.cfg.Integrations == nil {
		return nil, nil
	}
	out := &SecretIntegration{Name: name, Title: p.Title}
	out.SecretSet = shown(true)
	ask := policy.Ask{Action: "createIntegration", On: policy.Named(policy.Integration, name)}
	if d := c.Decide(ask); !d.Allow {
		a.recordRefusal(c, ask, d)
		out.Why = a.refusalOf(c, ask, d).Error
		return out, nil
	}
	rec, err := a.recordFrom(p, nil)
	if err != nil {
		out.Why = "its package needs more than a secret: " + err.Error() + "; add it with POST /api/v0/integrations"
		return out, nil
	}
	if rec.Secret == "" {
		out.Why = "its service takes no secret; add it with POST /api/v0/integrations"
		return out, nil
	}
	_, _, err = a.makeIntegration(r, rec, version, nil)
	if errors.Is(err, queue.ErrTreeRevoked) {
		return nil, err
	}
	// Another save or add may have made it meanwhile: what is kept now says.
	if now, kept := a.cfg.Integrations.Get(name); kept {
		return a.savedState(c, now, err == nil, nil)
	}
	out.Why = "it was removed as it was added"
	if err != nil {
		_, out.Why = integrationWords(err)
		var not *notAdded
		if errors.As(err, &not) {
			out.Why = not.why
		}
	}
	return out, nil
}

// savedState is savedSecret's answer for rec, kept: checked is how the
// check of its new secret failed, or nil.
func (a *API) savedState(c *caller, rec integration.Record, added bool, checked error) (*SecretIntegration, error) {
	now, kept := a.cfg.Integrations.Get(rec.Name)
	if !kept {
		return nil, nil
	}
	st, err := a.keptState(c, now)
	if err != nil {
		return nil, err
	}
	var not *notAdded
	if errors.As(checked, &not) && now.SecretVersion == rec.SecretVersion {
		st.Ready, st.Why = false, not.why
	}
	return &SecretIntegration{Name: now.Name, Title: now.Title, Added: added, Hosts: now.Hosts(), IntegrationState: st}, nil
}

// recordFrom is the integration package p makes with with, its inputs. Its
// error is in words for the caller.
func (a *API) recordFrom(p packages.Package, with map[string]json.RawMessage) (integration.Record, error) {
	in, bad := packages.FillIntegration(p, with)
	if bad != nil {
		return integration.Record{}, bad
	}
	rec, err := integration.Check(in)
	if err != nil {
		return integration.Record{}, err
	}
	rec.From, rec.Added = &integration.From{Package: p.Package, Version: p.Version}, a.cfg.Now().UTC()
	return rec, nil
}

func (a *API) removeIntegration(w http.ResponseWriter, r *http.Request, id string) {
	if !noBody(w, r) {
		return
	}
	if a.cfg.Integrations == nil {
		writeError(w, http.StatusNotFound, noIntegrations)
		return
	}
	by := jobs.EventBy(askedBy(r))
	err := a.withLive(r, func() error {
		a.toolsMu.Lock()
		defer a.toolsMu.Unlock()
		// Every add and remove holds toolsMu, so this is the record removed.
		rec, kept := a.cfg.Integrations.Get(id)
		if !kept {
			return integration.ErrNotFound
		}
		return a.cfg.Integrations.Remove(id, func(list []integration.Record) error {
			// The secret goes with it: the next add, wherever it points,
			// needs the secret set again (review P1, 2026-12-21). A failed
			// removal undoes the integration's. Only the secret the record
			// names: one that takes none leaves a secret of its name alone.
			if rec.Secret != "" && a.cfg.Secrets != nil {
				sec, err := credentials.ParseName(rec.Secret)
				if err != nil {
					return err
				}
				if err := a.cfg.Secrets.Remove(sec, credentials.Write{By: actorOf(r), Expect: credentials.Expect{Any: true}}); err != nil {
					return err
				}
			}
			// Recorded last, once every part of the removal is done: a
			// removal that fails records none (review 2 P2 5). One whose
			// event cannot be written keeps the integration, with its
			// secret gone, as secret.removed says.
			if err := a.recordChanged(event.Event{Kind: event.IntegrationRemoved, Integration: id, By: by},
				"integration.removed name=%s", id); err != nil {
				return err
			}
			a.syncIntegrations(list)
			return nil
		})
	})
	if a.integrationFailed(w, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// integrationFailed answers err, if there is one, and says whether it did.
func (a *API) integrationFailed(w http.ResponseWriter, err error) bool {
	if writeRevoked(w, err) {
		return true
	}
	if err == nil {
		return false
	}
	status, why := integrationWords(err)
	if status == http.StatusInternalServerError && why == internalWords {
		a.internal(w)
		return true
	}
	writeError(w, status, why)
	return true
}

// internalWords are an integration's change that failed inside AgentBus.
const internalWords = "it could not be saved or recorded; try again"

// integrationWords are the status and the fixed words of err, a change of an
// integration that was not made.
func integrationWords(err error) (int, string) {
	var not *notAdded
	switch {
	case errors.As(err, &not):
		return not.status, not.Error()
	case errors.Is(err, credentials.ErrNotUndone):
		return http.StatusInternalServerError, credentials.ErrNotUndone.Error()
	case errors.Is(err, integration.ErrExists):
		return http.StatusConflict, "an integration of that name is kept; remove it first"
	case errors.Is(err, integration.ErrNotFound):
		return http.StatusNotFound, noIntegration
	case errors.Is(err, integration.ErrFull):
		return http.StatusConflict, "too many integrations; remove some first"
	case errors.Is(err, errSecretMoved):
		return http.StatusConflict, "the integration's secret was set again or removed while it was being added, so nothing was added; add it again"
	}
	return http.StatusInternalServerError, internalWords
}

// syncIntegrations sets the tools of list, the integrations kept, on the
// registry and rebuilds the tools served. The caller holds toolsMu, or is
// New.
func (a *API) syncIntegrations(list []integration.Record) {
	var tools []toolreg.Tool
	owned := map[string]string{}
	for _, rec := range list {
		for _, name := range rec.Names() {
			owned[name] = rec.Name
		}
		for _, t := range rec.Served() {
			desc := strings.TrimSpace(t.Description)
			if desc == "" {
				desc = t.Name
			}
			with := ", with the person's account there; AgentBus adds the credential. Kind: "
			if rec.Secret == "" {
				with = ", which takes no credential. Kind: "
			}
			desc += "\n\n(Through the integration " + rec.Name + with + t.Kind + ".)"
			tools = append(tools, toolreg.Tool{Name: integration.ToolName(rec.Name, t.Name), Description: desc, Inputs: t.Inputs,
				Where: toolreg.WhereControl, Run: toolreg.Run{Kind: toolreg.RunIntegration, Integration: rec.Name, Tool: t.Name, IntegrationKind: t.Kind}})
		}
	}
	a.registry.SetIntegrations(tools, owned)
	a.rebuildTools()
}

// edge is the integrations' edge: control's secret store.
func (a *API) edge() *integration.Edge {
	return &integration.Edge{Secrets: a.cfg.Secrets, Via: a.cfg.IntegrationVia, Version: a.cfg.Build.Version}
}

// integrationAnnotations are MCP's hints for an integration tool, from its
// kind in the package. destructiveHint stays false, as for every tool
// (annotations): the rules decide, and codex refuses a destructive tool it
// cannot ask about.
func integrationAnnotations(kind string) map[string]any {
	read := kind == integration.KindRead
	return map[string]any{"readOnlyHint": read, "destructiveHint": false, "idempotentHint": read, "openWorldHint": true}
}

// keyAskRefused is the refusal of a call the rules ask a person about, made
// with a key: it has no turn to be held in.
const keyAskRefused = "Refused by the AgentBus gateway: Settings ask a person for this tool, and a call made with a key has no turn to hold it in. The call did not run."

// errSecretMoved: an add whose secret changed while it was being added.
var errSecretMoved = errors.New("api: the integration's secret changed while it was added")

// integrationActor is who acts through an integration or changes one: the
// person, or an agent held to its rules.
type integrationActor struct {
	person bool
	rules  gateway.Rules
}

// integrationActorOf is c as integrations see it, the one answer every
// integration route asks. A key never has more than whoever made it
// (review 2 P1 3): a key a turn made, at any depth, is no person's, and is
// held to the rules a Direct turn starting now takes (settings.NoRules of
// the rules kept now: every tool allowed, the forbids kept), as a turn is
// to its own. The person's own key, made by no turn, is the person's.
// STOPGAP until policy on keys (0.7.2 item 4) gives each key its own.
func (a *API) integrationActorOf(c *caller) (integrationActor, error) {
	if c.Turn != "" {
		return integrationActor{rules: c.toolRules()}, nil
	}
	if c.KeyID == "" {
		return integrationActor{person: true}, nil
	}
	byAgent, err := a.keyMadeByAgent(c.KeyID)
	if err != nil || !byAgent {
		return integrationActor{person: !byAgent}, err
	}
	p, err := a.rulesOf(run.Grant{})
	if err != nil {
		return integrationActor{}, err
	}
	p, _ = settings.NoRules(p)
	return integrationActor{rules: gateway.Rules{Allow: p.Allow, Ask: p.Ask, Forbid: p.Forbid}}, nil
}

// keyMadeByAgent says an agent's turn made key id, or a key above it: such a
// key names the turn, or has an agent's own key up its chain (queue.Key.ByTurn,
// Agent, MadeBy). A link the keys no longer list was revoked:
// queue.ErrTreeRevoked, so the answer is never wider than the record shows.
func (a *API) keyMadeByAgent(id string) (bool, error) {
	if a.cfg.Keys == nil {
		return false, nil
	}
	ks, err := a.cfg.Keys.Keys(queue.DefaultTeam)
	if err != nil {
		return false, err
	}
	byID := make(map[string]queue.Key, len(ks))
	for _, k := range ks {
		byID[k.ID] = k
	}
	for seen := map[string]bool{}; !seen[id]; {
		seen[id] = true
		k, ok := byID[id]
		switch {
		case !ok:
			return true, queue.ErrTreeRevoked
		case k.Agent != "" || k.ByTurn != "":
			return true, nil
		case k.MadeBy == "":
			return false, nil
		}
		id = k.MadeBy
	}
	return true, nil
}

// integrationListed says c's list holds the integration tool name: an
// agent, a turn or a key a turn made, whose rules allow it by name.
// STOPGAP until policy on keys: the tool-name rules are who may use an
// integration.
func (a *API) integrationListed(c *caller, name string) bool {
	act, err := a.integrationActorOf(c)
	if err != nil || act.person {
		return false
	}
	if dec, _ := gateway.DecideTool(act.rules, "tool:*"); dec == gateway.Refuse {
		return false
	}
	dec, _ := gateway.DecideTool(act.rules, name)
	return dec == gateway.Allow
}

// gateIntegration decides one call through an integration by its caller's
// rules, by name (the stopgap), for every caller (integrationActorOf): ok
// false has refused it, with what the agent reads. The person's own key is
// not held to the rules, as for any tool call (gateToolCall).
func (a *API) gateIntegration(r *http.Request, c *caller, name string, args map[string]any) (bool, toolResult) {
	act, err := a.integrationActorOf(c)
	if errors.Is(err, queue.ErrTreeRevoked) {
		res := toolFail(toolStatus(http.StatusUnauthorized) + ": a valid bearer token is required")
		res.status = http.StatusUnauthorized
		return false, res
	}
	if err != nil {
		res := toolFail(toolStatus(http.StatusInternalServerError) + ": who is calling could not be read, so the call did not leave")
		res.status = http.StatusInternalServerError
		return false, res
	}
	if act.person {
		return true, toolResult{}
	}
	g := &c.Grant
	dec, rule := gateway.DecideTool(act.rules, name)
	if all, allRule := gateway.DecideTool(act.rules, "tool:*"); all == gateway.Refuse {
		dec, rule = all, allRule
	}
	switch dec {
	case gateway.Refuse:
		if res, ok := a.recordToolRefused(r, g, name, args, rule); !ok {
			return false, res
		}
		return false, toolFail(refusedToolText(rule))
	case gateway.Ask:
		if c.Turn == "" {
			// A held call waits in its turn; a key has none to hold it in.
			// Unreached while a key takes a Direct turn's rules, which ask
			// nothing (settings.NoRules); kept so an ask never passes.
			if res, ok := a.recordToolRefused(r, g, name, args, rule); !ok {
				return false, res
			}
			return false, toolFail(keyAskRefused)
		}
		return a.holdToolCall(r, g, name, args)
	}
	return true, toolResult{}
}

// integrationCall is one call through an integration, for its two events.
type integrationCall struct {
	a     *API
	r     *http.Request
	g     *run.Grant
	rec   integration.Record
	name  string // the tool's or path's name, <integration>_<part>
	kind  string
	id    string
	start time.Time
	by    *event.By
	// repo is the repository, when the call names one: git's path, or a
	// tool call's arguments (integration.Record.RepositoryOf). sent is a git
	// form's: the bytes of the turn's request that went up.
	repo string
	sent int64
}

func (a *API) newIntegrationCall(r *http.Request, c *caller, rec integration.Record, name, kind string) *integrationCall {
	return &integrationCall{a: a, r: r, g: &c.Grant, rec: rec, name: name, kind: kind, id: "ic_" + randomHex(8), start: a.cfg.Now(), by: jobs.EventBy(c.actor())}
}

func (ic *integrationCall) event(kind event.Kind) event.Event {
	// By is the resolved caller: the key's person, or the turn's agent
	// (review P2, 2026-12-21: a key's call recorded no by).
	return event.Event{ID: newEventID(), Kind: kind, Time: ic.a.cfg.Now().UTC(), Session: ic.g.Session, Turn: ic.g.Turn,
		Integration: ic.rec.Name, ToolName: ic.name, ToolID: ic.id, IntegrationKind: ic.kind, Secret: ic.rec.Secret, SecretVersion: ic.rec.SecretVersion, By: ic.by, Repository: ic.repo, IntegrationSent: ic.sent}
}

// requested records integration.requested, if the turn's token is live:
// false once it answered 401's words.
func (ic *integrationCall) requested() error {
	e := ic.event(event.IntegrationRequested)
	err := ic.a.withLive(ic.r, func() error {
		_, _, err := ic.a.cfg.Store.Append(e)
		return err
	})
	if err != nil && !errors.Is(err, queue.ErrTreeRevoked) && ic.a.cfg.Logf != nil {
		ic.a.cfg.Logf("store.error what=%s", e.Kind)
	}
	if err == nil && ic.a.cfg.Logf != nil {
		ic.a.cfg.Logf("integration.requested name=%s tool=%s kind=%s turn=%s", ic.rec.Name, ic.name, ic.kind, ic.g.Turn)
	}
	return err
}

// completed records integration.completed: always, once a requested was.
func (ic *integrationCall) completed(status int, bytes int64, why string) {
	e := ic.event(event.IntegrationCompleted)
	e.Status, e.IntegrationBytes, e.Error = status, bytes, why
	ms := ic.a.cfg.Now().Sub(ic.start).Milliseconds()
	e.LatencyMS = &ms
	if _, _, err := ic.a.cfg.Store.Append(e); err != nil && ic.a.cfg.Logf != nil {
		ic.a.cfg.Logf("store.error what=%s", e.Kind)
	}
	if ic.a.cfg.Logf != nil {
		ic.a.cfg.Logf("integration.completed name=%s tool=%s status=%d sent=%d bytes=%d turn=%s", ic.rec.Name, ic.name, status, ic.sent, bytes, ic.g.Turn)
	}
}

// runIntegration runs one integration tool call: gate by name, record,
// call with the secret, record, answer.
func (a *API) runIntegration(r *http.Request, st servedTool, args map[string]any) toolResult {
	c := callerOf(r)
	if a.cfg.Integrations == nil {
		return toolFail(noIntegrations)
	}
	rec, ok := a.cfg.Integrations.Get(st.def.Run.Integration)
	if !ok {
		return toolFail("the integration " + st.def.Run.Integration + " is no longer kept")
	}
	gone := toolFail("the integration " + rec.Name + " no longer offers this tool")
	tool, ok := rec.ServedTool(st.def.Name)
	if !ok {
		return gone
	}
	if ok, res := a.gateIntegration(r, c, st.def.Name, args); !ok {
		return res
	}
	// A person may have been asked meanwhile: the integration must be the one
	// asked about, not another added since by its name, and serve the tool
	// still. The call goes on with the record it started with, whose version of
	// the secret is the only one it takes: what was allowed is that one's call.
	now, _ := a.cfg.Integrations.Get(rec.Name)
	if _, ok := now.ServedTool(st.def.Name); !ok || !now.Same(rec) {
		return gone
	}
	ic := a.newIntegrationCall(r, c, rec, st.def.Name, tool.Kind)
	ic.repo = rec.RepositoryOf(args)
	if err := ic.requested(); err != nil {
		res := toolFail(toolStatus(http.StatusUnauthorized) + ": a valid bearer token is required")
		if !errors.Is(err, queue.ErrTreeRevoked) {
			res = toolFail(toolStatus(http.StatusInternalServerError) + ": the call could not be recorded, so it did not leave")
		}
		return res
	}
	ans, err := a.edge().CallTool(r.Context(), rec, tool.Name, args)
	var ref *integration.Refused
	if err != nil {
		why := "the call through the integration failed"
		if errors.As(err, &ref) {
			why = ref.Why
		}
		ic.completed(ans.Status, ans.Bytes, why)
		return toolFail("The call through the integration " + rec.Name + " did not complete: " + why)
	}
	why := ""
	if ans.IsError {
		why = "the integration's tool answered with an error"
	}
	ic.completed(ans.Status, ans.Bytes, why)
	text := ans.Text
	if text == "" {
		text = "(the tool answered with no text)"
	}
	return toolResult{Content: []textContent{{"text", text}}, IsError: ans.IsError}
}

// integrationHTTP passes one request of a turn through an integration's
// http form: GET and POST /api/v0/integrations/{id}/http/{path}.
func (a *API) integrationHTTP(w http.ResponseWriter, r *http.Request, id string) {
	if a.cfg.Integrations == nil {
		writeError(w, http.StatusNotFound, noIntegrations)
		return
	}
	rec, ok := a.cfg.Integrations.Get(id)
	if !ok || rec.HTTP == nil {
		writeError(w, http.StatusNotFound, noIntegration)
		return
	}
	rest := r.PathValue("path")
	p, ok := rec.HTTP.PathFor(r.Method, rest)
	if !ok {
		writeError(w, http.StatusNotFound, "the integration "+rec.Name+" passes no such path")
		return
	}
	if why := integration.Query(r.URL.RawQuery); why != "" {
		writeError(w, http.StatusBadRequest, why)
		return
	}
	c := callerOf(r)
	name := integration.ToolName(rec.Name, p.Name)
	body, refused := integration.Body(r)
	ic := a.newIntegrationCall(r, c, rec, name, p.Kind)
	if refused == nil {
		if ok, res := a.gateIntegration(r, c, name, integration.PassArgs(rest)); !ok {
			status := res.status
			if status == 0 {
				status = http.StatusForbidden
			}
			writeError(w, status, toolText(res))
			return
		}
	}
	if err := ic.requested(); err != nil {
		if writeRevoked(w, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "the call could not be recorded, so it did not leave")
		return
	}
	if refused != nil {
		ic.completed(0, 0, refused.Why)
		writeError(w, http.StatusForbidden, refused.Why)
		return
	}
	sent, err := a.edge().Pass(r.Context(), rec, rest, r.URL.RawQuery, r, body, w)
	var ref *integration.Refused
	switch {
	case err == nil:
		ic.completed(sent.Status, sent.Bytes, "")
	case errors.As(err, &ref):
		ic.completed(sent.Status, sent.Bytes, ref.Why)
		switch {
		case ref.Status != 0:
			writeError(w, ref.Status, ref.Why)
		case ref.NotSent || sent.Status == 0:
			writeError(w, http.StatusBadGateway, ref.Why)
		}
	default:
		ic.completed(sent.Status, sent.Bytes, "the call through the integration failed")
	}
}

// toolText is a tool result's text, for an HTTP answer.
func toolText(res toolResult) string {
	var parts []string
	for _, c := range res.Content {
		parts = append(parts, c.Text)
	}
	return strings.Join(parts, "\n")
}
