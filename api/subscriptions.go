package api

// The person's keys, and the plans of the tools' own logins: what the
// cockpit's Keys tab shows. Since 0.6.11 a plan turn uses its tool's own
// login on the machine that runs it, and control holds no personal login:
// Connect and its routes are removed. A token file a Connect kept before is
// never read, and AgentBus never removes it on its own (keep data): it is
// listed, by harness and date only, until the person removes it
// (DELETE /api/v0/subscriptions/{id}). Each machine's login of each tool is
// in its runner's report (GET /api/v0/runners). Plan
// usage is read from the replies of turns on the tools' own logins, keyed by
// account, else by runner. An API key or a Direct turn only: a Copy or
// Sandbox turn's token never sees or changes these. No reply ever holds a token or a key. The one exception is
// plan usage (GET /api/v0/plan-usage), which a turn token reads so an agent
// can plan around a limit: numbers, times and the vendor's word, nothing else.

import (
	"errors"
	"github.com/staysup/agentbus/run"
	"net/http"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
)

// SubscriptionList is GET /api/v0/subscriptions.
type SubscriptionList struct {
	Subscriptions []SubscriptionState `json:"subscriptions" doc:"One per harness whose subscription can be connected here."`
	// APIKeys is the one place a stored key's "is it set" is answered, by
	// name (openrouter included). Never a key.
	APIKeys map[string]credentials.KeyStatus `json:"api_keys" doc:"Whether each vendor's key is set in Settings (PUT /api/v0/subscriptions/{name}/key), by its name: anthropic (claude), openai (codex), gemini (agy), openrouter and xai (the xai provider, for opencode). Never a key."`
	// EnvKeys answers "is a key available from the environment" for the
	// variables saved agents name in key_env, so a cockpit can show a key-set
	// dot without the agent carrying its own copy.
	EnvKeys map[string]bool `json:"env_keys" doc:"For each environment variable an openrouter agent reads its key from in key_env, whether it is set where control runs, read at request time: always the default OPENROUTER_API_KEY, plus every other key_env a saved openrouter agent names. Names only, never values. A key set in Settings (api_keys.openrouter) covers every openrouter agent regardless of this."`
}

// KeyInput is the body of PUT /api/v0/subscriptions/<name>/key.
type KeyInput struct {
	Key string `json:"key" doc:"The key, as pasted. Spaces and line ends around it are removed. It is kept on control and never shown, logged or recorded."`
}

// SubscriptionState is one harness whose own login a plan turn uses: its
// plan usage, and the token file a Connect left on control before 0.6.11.
type SubscriptionState struct {
	Harness string `json:"harness" doc:"The harness, such as claude."`
	// LeftAt: a token file a Connect kept is still on control.
	LeftAt     *time.Time    `json:"left_at,omitempty" doc:"A token file a Connect kept on control before 0.6.11 is still there, in the subscriptions folder of control's data folder, last written at this time. It is never read, and AgentBus never removes it on its own: remove it with DELETE /api/v0/subscriptions/{id}. Absent when there is none."`
	Usage      []PlanReading `json:"usage,omitempty" doc:"How much of the plan is used, per window, as the vendor said on the latest model reply of a turn on the tool's own login: one reading per account and window (an account on two machines is one reading), or per runner and window for a tool whose status names no account. Shortest window first. Absent until such a reply: claude and codex say it on each reply; agy says it on startup; other harnesses do not."`
	UsageKnown *bool         `json:"usage_known,omitempty" doc:"Whether plan usage is known: true when at least one window has been read on a turn on the tool's own login, false when none has (unknown, not unused)."`
}

// PlanReading is one window of a subscription's plan, from its latest
// plan.usage.
type PlanReading struct {
	Window        string     `json:"window" doc:"The vendor's name for the window: 5h or 7d for claude, primary or secondary for codex."`
	WindowMinutes int        `json:"window_minutes,omitempty" doc:"The window's length in minutes, such as 300 (5 hours) or 10080 (a week). Absent when the vendor did not say."`
	UsedPercent   float64    `json:"used_percent" doc:"How much of the window is used, 0 to 100. It can pass 100 when the plan is over its limit."`
	ResetsAt      *time.Time `json:"resets_at,omitempty" doc:"When the window resets, as the vendor says."`
	Status        string     `json:"status,omitempty" doc:"The vendor's own word for the window, such as allowed or rejected (claude)."`
	ReadAt        time.Time  `json:"read_at" doc:"When it was read. A reading is stored when it changes, and again every 10 minutes at most while calls keep it the same, so an older one means no call used the plan since. agy's is also read by each runner's probe (agy usage), so it stays recent while that runner runs."`
	Runner        string     `json:"runner,omitempty" doc:"The runner whose turn's reply, or whose probe of the tool's status command (agy usage), it was read from. Two machines on one account show one reading, the latest, under the runner that read it."`
}

// PlanUsageList is GET /api/v0/plan-usage: the plan usage of
// SubscriptionList and nothing else of it, so a turn token may read it.
type PlanUsageList struct {
	Subscriptions []SubscriptionUsage `json:"subscriptions" doc:"One per harness whose own login a plan turn uses, as in GET /api/v0/subscriptions."`
}

// SubscriptionUsage is one connected subscription's plan usage.
type SubscriptionUsage struct {
	Harness    string        `json:"harness" doc:"The harness, such as claude."`
	Usage      []PlanReading `json:"usage" doc:"How much of the plan is used, per window, as in GET /api/v0/subscriptions. Shortest window first. Empty until a reply of a turn on the tool's own login, or a runner's probe of its status command (agy), said it."`
	UsageKnown bool          `json:"usage_known" doc:"At least one window has been read. False means unknown, not unused."`
}

const noSubscriptions = "this service keeps no keys: it is not control"

// The keys are the owner's, so every route of them is run.ActAdmin, the
// reads too. Plan usage is a route of its own rather than a filtered copy of
// the list, so each route has one action and one reply shape, whoever calls
// it.
var subscriptionRoutes = []route{
	{method: "GET", path: "/api/v0/plan-usage", op: "listPlanUsage", action: run.ActRead,
		tag:     "Settings",
		summary: "List plan usage",
		doc: "How much of each tool's plan is used, per window, with when each window resets and the vendor's word for it, as read from the replies of turns on the tool's own login: the usage of GET /api/v0/subscriptions and nothing else of it. " +
			"A turn token reads it too, so an agent can see whether a plan is near its 5-hour or weekly limit before it asks that agent for work. " +
			"No login, token, key or account is in it.",
		replies: []reply{ok(200, PlanUsageList{}, "The usage."), fail(404, noSubscriptions)},
		at:      atNothing,
		serve:   plain((*API).listPlanUsage)},
	{method: "GET", path: "/api/v0/subscriptions", op: "listSubscriptions", action: run.ActAdmin,
		tag:     "Settings",
		summary: "List keys and plans",
		doc: "What the Keys tab shows from control: the keys set there (api_keys), and for each harness whose own login a plan turn uses, how much of its plan is used (usage, with usage_known false when no reading has come yet) and whether a token file a Connect kept before 0.6.11 is left on control (left_at), for the person to remove (DELETE /api/v0/subscriptions/{id}). " +
			"Since 0.6.11 a plan turn uses its tool's own login on the machine that runs it. Whether each tool is logged in on each machine is in GET /api/v0/runners (login, per CLI, per runner): yes, no, ineligible or unknown. A plan turn on a machine where its tool is not logged in, or logged in with an account its vendor says is not eligible, ends failed with a sentence that says what to do there. Plan usage comes from the tool's model calls, and for agy also from its status command (agy usage), which each runner runs on its own probe schedule. Control holds no personal login, and never reads a token file left from before.",
		replies: []reply{ok(200, SubscriptionList{}, "The keys and plans."), fail(404, noSubscriptions)},
		serve:   plain((*API).listSubscriptions)},
	{method: "DELETE", path: "/api/v0/subscriptions/{id}", op: "removeStoredToken", action: run.ActAdmin,
		idDoc:   "A harness, such as claude. A harness with no plan, or another shape, gets 404.",
		tag:     "Settings",
		summary: "Remove a stored token",
		doc: "Remove the token file a Connect kept on control for this harness before 0.6.11, and the home it kept beside it (agy's), from the subscriptions folder of control's data folder: Remove on the Keys tab. " +
			"Nothing reads the file since 0.6.11, and AgentBus never removes it on its own: only this call does, when the person asks. Turns are not affected: a plan turn uses the tool's own login on its machine. " +
			"left_at in GET /api/v0/subscriptions is then absent. Nothing left is not an error. No body is read.",
		replies: []reply{{status: 204, doc: "Removed, or nothing was left.", empty: true}, badRequest, fail(404, "Not a harness with a plan, or this service keeps no keys: it is not control."), storeFailed},
		serve:   (*API).removeStoredToken},
}

// keyRoutes are PUT and DELETE /api/v0/subscriptions/<name>/key for each key
// that can be set in Settings: the OpenRouter key, each vendor's API key
// (harness.Info.APIKey) and each provider's key (harness.Providers).
func keyRoutes() []route {
	var out []route
	for _, name := range credentials.KeyNames {
		label, use := keyLabel(name), keyUse(name)
		op, p := keyOp(name), path.Join("/api/v0/subscriptions", name, "key")
		out = append(out, route{method: "PUT", path: p, op: "set" + op + "Key", action: run.ActAdmin,
			tag:     "Settings",
			summary: "Set the " + label,
			doc: "Keep the person's " + label + " on control, in place of any set before, as on the Keys tab. It is kept in the subscriptions folder of control's data folder, " +
				"readable by its owner only, and is never shown, logged or put in the record. " + use + " The reply holds no key.",
			body:    KeyInput{},
			replies: []reply{{status: 204, doc: "Kept.", empty: true}, badRequest, fail(404, noSubscriptions), storeFailed},
			serve:   func(a *API, w http.ResponseWriter, r *http.Request, _ string) { a.setKey(w, r, name) }},
			route{method: "DELETE", path: p, op: "remove" + op + "Key", action: run.ActAdmin,
				tag:     "Settings",
				summary: "Remove the " + label,
				doc:     "Forget the " + label + " set in Settings. " + keyGone(name) + " No key set is not an error. No body is read.",
				replies: []reply{{status: 204, doc: "Removed.", empty: true}, badRequest, fail(404, noSubscriptions), storeFailed},
				serve:   func(a *API, w http.ResponseWriter, r *http.Request, _ string) { a.removeKey(w, r, name) }})
	}
	return out
}

// keyOp is name as it goes in an operationId: OpenRouter, Anthropic.
func keyOp(name string) string {
	if name == credentials.AccessOpenRouter {
		return "OpenRouter"
	}
	if name == credentials.KeyOpenAI {
		return "OpenAI"
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

// providerOfKey is the provider whose key is named name.
func providerOfKey(name string) (harness.Provider, bool) {
	for _, p := range harness.Providers {
		if p.Key != "" && p.Key == name {
			return p, true
		}
	}
	return harness.Provider{}, false
}

// keyLabel is the key's name for the person, such as Anthropic API key.
func keyLabel(name string) string {
	if name == credentials.AccessOpenRouter {
		return "OpenRouter key"
	}
	if p, ok := providerOfKey(name); ok {
		return p.KeyLabel
	}
	for _, h := range harness.All() {
		if k := h.Info().APIKey; k != nil && k.Name == name {
			return k.Label
		}
	}
	return name + " key"
}

// keyHarnesses are the harnesses whose access "api" uses the key name.
func keyHarnesses(name string) []string {
	var out []string
	for _, h := range harness.All() {
		if k := h.Info().APIKey; k != nil && k.Name == name {
			out = append(out, h.Info().Name)
		}
	}
	return out
}

// keyUse says what the key named name is used for.
func keyUse(name string) string {
	if name == credentials.AccessOpenRouter {
		return "Control adds it to every OpenRouter agent's model calls; it wins over the variable an agent names (key_env), which is used only while no key is set here."
	}
	if p, ok := providerOfKey(name); ok {
		return "Control's relay adds it to the model calls of every agent with access " + p.Name +
			", which never holds it: the agent gets a placeholder, and the key goes in on the way to the provider."
	}
	return "Control's relay adds it to the model calls of every " + strings.Join(keyHarnesses(name), " and ") +
		" agent with access api, which never holds it: the agent gets a placeholder, and the key goes in on the way to the vendor."
}

// keyGone says what happens once the key named name is removed.
func keyGone(name string) string {
	if name == credentials.AccessOpenRouter {
		return "OpenRouter agents then read their key from the variable they name (key_env), where control runs, or are refused."
	}
	if p, ok := providerOfKey(name); ok {
		return "Turns of agents with access " + p.Name + " are then refused until a key is set again."
	}
	return "Turns of agents with access api on it are then refused until a key is set again."
}

func (a *API) setKey(w http.ResponseWriter, r *http.Request, name string) {
	if a.cfg.Subscriptions == nil {
		writeError(w, http.StatusNotFound, noSubscriptions)
		return
	}
	var in KeyInput
	if !decodeObject(r, &in) {
		writeError(w, http.StatusBadRequest, "the body must be one JSON object with key")
		return
	}
	err := a.withLive(r, func() error {
		return a.cfg.Subscriptions.SetKey(name, in.Key)
	})
	if writeRevoked(w, err) {
		return
	}
	a.forgetModels(name)
	switch {
	case errors.Is(err, credentials.ErrBadKey):
		writeError(w, http.StatusBadRequest, err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, "the key could not be kept")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a *API) removeKey(w http.ResponseWriter, r *http.Request, name string) {
	if !noBody(w, r) {
		return
	}
	if a.cfg.Subscriptions == nil {
		writeError(w, http.StatusNotFound, noSubscriptions)
		return
	}
	err := a.withLive(r, func() error {
		return a.cfg.Subscriptions.RemoveKey(name)
	})
	if writeRevoked(w, err) {
		return
	}
	a.forgetModels(name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "the key could not be removed")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// planHarnesses are the harnesses whose own login a plan turn uses
// (harness.Offers subscription), and any other a token file was left for,
// in registry order.
func (a *API) planHarnesses() []string {
	var out []string
	for _, h := range harness.All() {
		if _, left := a.left(h.Info().Name); harness.Offers(h.Info(), harness.Subscription) || left {
			out = append(out, h.Info().Name)
		}
	}
	return out
}

// left is what a Connect before 0.6.11 left on control for the harness
// name: its token file, and the home its registry entry says was kept beside
// it (harness.Info.Leftover).
func (a *API) left(name string) (credentials.Left, bool) {
	h, ok := harness.Get(name)
	if !ok {
		return credentials.Left{}, false
	}
	return a.cfg.Subscriptions.Left(name, h.Info().Leftover)
}

// removeStoredToken is the person's Remove of a stored token: the one call
// that removes what a Connect left. A harness that offers no plan and has
// nothing left gets 404, as a name not in the registry does.
func (a *API) removeStoredToken(w http.ResponseWriter, r *http.Request, id string) {
	if !noBody(w, r) {
		return
	}
	if a.cfg.Subscriptions == nil {
		writeError(w, http.StatusNotFound, noSubscriptions)
		return
	}
	h, ok := harness.Get(id)
	if !ok || !slices.Contains(a.planHarnesses(), id) {
		writeError(w, http.StatusNotFound, "no such harness with a plan")
		return
	}
	err := a.withLive(r, func() error {
		return a.cfg.Subscriptions.RemoveStoredToken(id, h.Info().Leftover)
	})
	if writeRevoked(w, err) {
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "the stored token could not be removed")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) listSubscriptions(w http.ResponseWriter, r *http.Request) {
	m := a.cfg.Subscriptions
	if m == nil {
		writeError(w, http.StatusNotFound, noSubscriptions)
		return
	}
	out := SubscriptionList{Subscriptions: []SubscriptionState{}}
	plans := a.planUsage()
	for _, h := range a.planHarnesses() {
		s := SubscriptionState{Harness: h}
		if l, ok := a.left(h); ok {
			s.LeftAt = &l.At
		}
		s.Usage = usageOf(plans, h)
		known := len(s.Usage) > 0
		s.UsageKnown = &known
		out.Subscriptions = append(out.Subscriptions, s)
	}
	// A key file that cannot be read shows as not set: a turn then says why.
	// openrouter is one of the names, so it is in api_keys like the rest.
	out.APIKeys = map[string]credentials.KeyStatus{}
	for _, name := range credentials.KeyNames {
		out.APIKeys[name], _ = m.KeyStatus(name)
	}
	// env_keys: the variables saved openrouter agents name in key_env, and
	// whether control's own environment holds each, read now. So the one
	// place "is a key available" is answered is here, not a copy on each agent.
	out.EnvKeys = map[string]bool{}
	// The default variable a new openrouter agent reads is always reported, so
	// the new-agent form can say whether it is set before any agent names it.
	out.EnvKeys[agents.DefaultKeyEnv] = a.envSet(agents.DefaultKeyEnv)
	if a.cfg.Agents != nil {
		for _, ag := range a.cfg.Agents.List() {
			if ag.Access == harness.OpenRouter && ag.KeyEnv != "" {
				out.EnvKeys[ag.KeyEnv] = a.envSet(ag.KeyEnv)
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// listPlanUsage is the usage of listSubscriptions and nothing else of it.
func (a *API) listPlanUsage(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Subscriptions == nil {
		writeError(w, http.StatusNotFound, noSubscriptions)
		return
	}
	out := PlanUsageList{Subscriptions: []SubscriptionUsage{}}
	plans := a.planUsage()
	for _, h := range a.planHarnesses() {
		u := usageOf(plans, h)
		if u == nil {
			u = []PlanReading{}
		}
		out.Subscriptions = append(out.Subscriptions, SubscriptionUsage{Harness: h, Usage: u, UsageKnown: len(u) > 0})
	}
	writeJSON(w, http.StatusOK, out)
}

// planUsage is the latest plan.usage per vendor, subscription and window.
// A record that cannot be read shows no usage: the listing still answers.
func (a *API) planUsage() []event.Event {
	if a.cfg.Store == nil {
		return nil
	}
	evs, err := a.cfg.Store.PlanUsage()
	if err != nil {
		return nil
	}
	return evs
}

// usageOf is harness's readings among plans of turns on the tool's own login,
// shortest window first. A reading of a token control kept before 0.6.11
// (one with a connection) is left out: that token is no longer used.
func usageOf(plans []event.Event, harness string) []PlanReading {
	var out []PlanReading
	for _, e := range plans {
		p := e.Plan
		if p.Subscription != harness || p.Connection != "" {
			continue
		}
		out = append(out, PlanReading{Window: p.Window, WindowMinutes: p.WindowMinutes, UsedPercent: p.UsedPercent,
			ResetsAt: p.ResetsAt, Status: p.Status, ReadAt: e.Time, Runner: p.Runner})
	}
	sort.SliceStable(out, func(i, j int) bool {
		mi, mj := out[i].WindowMinutes, out[j].WindowMinutes
		if (mi == 0) != (mj == 0) {
			return mj == 0
		}
		return mi < mj
	})
	return out
}
