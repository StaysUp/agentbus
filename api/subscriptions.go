package api

// The person's own subscriptions, for runners on their own machines: each
// harness's sign-in, connected once on control with the vendor's own login
// (package credentials), so control's gateway adds it to the model calls of
// agents on those runners, which hold none. Every runner is the person's
// own: a machine joins only when they approve its code. The main token only: a turn token never
// sees or starts these. No reply ever holds a token. The one exception is plan
// usage (GET /api/v0/plan-usage), which a turn token reads so an agent
// can plan around a limit: numbers, times and the vendor's word, nothing else.

import (
	"errors"
	"github.com/staysup/agentbus/run"
	"net/http"
	"path"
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

// SubscriptionState is one harness's subscription, and its connect if one
// was started since control started.
type SubscriptionState struct {
	Harness     string            `json:"harness" doc:"The harness, such as claude."`
	Connected   bool              `json:"connected" doc:"A token is kept for it on control."`
	ConnectedAt *time.Time        `json:"connected_at,omitempty" doc:"When it was connected."`
	ExpiresAt   *time.Time        `json:"expires_at,omitempty" doc:"When the token stops working, as the vendor says. Without renews, connect again before then."`
	Renews      bool              `json:"renews" doc:"Control renews the token itself before it expires, with what the login gave it (codex's ChatGPT sign-in), or runs the harness to renew its own (agy's Google sign-in)."`
	Expired     bool              `json:"expired" doc:"The sign-in cannot be used: its time is up, or the vendor refused to renew it. Connect again."`
	Error       string            `json:"error,omitempty" doc:"Why it cannot be used, when it cannot."`
	Connect     *credentials.View `json:"connect,omitempty" doc:"The latest connect, while control runs. Its links and one-time code are shown only while it runs."`
	Usage       []PlanReading     `json:"usage,omitempty" doc:"How much of the plan is used, per window, as the vendor said on the latest model reply that carried this subscription's current connect (plan.usage). Shortest window first. Absent until such a reply on this connect: claude and codex say it on each reply; agy says it on startup; other harnesses do not."`
	UsageKnown  *bool             `json:"usage_known,omitempty" doc:"Whether plan usage is known for this connected subscription: true when at least one window has been read on the current connect, false when connected but no reading has arrived yet (unknown). Absent when not connected."`
}

// PlanReading is one window of a subscription's plan, from its latest
// plan.usage.
type PlanReading struct {
	Window        string     `json:"window" doc:"The vendor's name for the window: 5h or 7d for claude, primary or secondary for codex."`
	WindowMinutes int        `json:"window_minutes,omitempty" doc:"The window's length in minutes, such as 300 (5 hours) or 10080 (a week). Absent when the vendor did not say."`
	UsedPercent   float64    `json:"used_percent" doc:"How much of the window is used, 0 to 100. It can pass 100 when the plan is over its limit."`
	ResetsAt      *time.Time `json:"resets_at,omitempty" doc:"When the window resets, as the vendor says."`
	Status        string     `json:"status,omitempty" doc:"The vendor's own word for the window, such as allowed or rejected (claude)."`
	ReadAt        time.Time  `json:"read_at" doc:"When it was read. A reading is stored when it changes, and again every 10 minutes at most while calls keep it the same, so an older one means no call used the subscription since."`
}

// PlanUsageList is GET /api/v0/plan-usage: the plan usage of
// SubscriptionList and nothing else of it, so a turn token may read it.
type PlanUsageList struct {
	Subscriptions []SubscriptionUsage `json:"subscriptions" doc:"One per connected subscription. A harness that is not connected is left out."`
}

// SubscriptionUsage is one connected subscription's plan usage.
type SubscriptionUsage struct {
	Harness    string        `json:"harness" doc:"The harness, such as claude."`
	Usage      []PlanReading `json:"usage" doc:"How much of the plan is used, per window, as in GET /api/v0/subscriptions. Shortest window first. Empty until a model reply on the current connect said it."`
	UsageKnown bool          `json:"usage_known" doc:"At least one window has been read on the current connect. False means unknown, not unused."`
}

// ConnectInput is the body of POST /api/v0/subscriptions/{id}/connect/input.
type ConnectInput struct {
	Line string `json:"line" doc:"One line for the login, such as the code the browser showed. It is never kept or shown."`
}

const noSubscriptions = "this service connects no subscriptions: it is not control"

// The subscriptions are the owner's sign-ins, so every route of them is
// run.ActAdmin, the reads too: a login in progress shows its link and one-time
// code, and an agent never follows or finishes a sign-in (O2.3, limit 3). Plan
// usage is a route of its own rather than a filtered copy of the list, so each
// route has one action and one reply shape, whoever calls it.
var subscriptionRoutes = []route{
	{method: "GET", path: "/api/v0/plan-usage", op: "listPlanUsage", action: run.ActRead,
		tag:     "Settings",
		summary: "List plan usage",
		doc: "How much of each connected subscription's plan is used, per window, with when each window resets and the vendor's word for it: the usage of GET /api/v0/subscriptions and nothing else of it. " +
			"A turn token reads it too, so an agent can see whether a subscription is near its 5-hour or weekly limit before it asks that agent for work. " +
			"No sign-in, token, key, expiry or connect is in it.",
		replies: []reply{ok(200, PlanUsageList{}, "The usage."), fail(404, noSubscriptions)},
		at:      atNothing,
		serve:   plain((*API).listPlanUsage)},
	{method: "GET", path: "/api/v0/subscriptions", op: "listSubscriptions", action: run.ActAdmin,
		tag:     "Settings",
		summary: "List subscriptions",
		doc: "The person's own subscriptions that control can add to the model calls of agents on their runners, which hold no sign-in: " +
			"for each harness, whether it is connected and until when, and how much of its plan is used (usage, with usage_known false when connected with no reading yet). A connected one is used for every turn, on one machine (agentbus up) as on every approved runner; a turn whose harness is not connected is refused with \"connect your <harness> subscription in Settings\".",
		replies: []reply{ok(200, SubscriptionList{}, "The subscriptions."), fail(404, noSubscriptions)},
		serve:   plain((*API).listSubscriptions)},
	{method: "POST", path: "/api/v0/subscriptions/{id}/connect", op: "connectSubscription", action: run.ActAdmin,
		idDoc:   "A harness, such as claude. Another shape gets 404.",
		tag:     "Settings",
		summary: "Connect a subscription",
		doc: "Start the harness's own login on control (for claude: claude setup-token; for codex: codex login --device-auth; for agy: agy acp --login). " +
			"Of what it prints, only the links come back, and a one-time code to enter at the link. For claude: open the link, sign in, and " +
			"send the code the browser shows with POST .../connect/input; agy the same. For codex: open the link, sign in, and enter the code; the login " +
			"ends by itself. The sign-in is kept in control's data folder, readable by its owner only, and never shown; codex's is renewed " +
			"by control before it expires, and agy's by agy, which control runs. A login already running is answered as it is. No body is read.",
		replies: []reply{ok(202, credentials.View{}, "The login, running."), badRequest, fail(404, "No login for this harness here."),
			fail(500, "The login could not be started.")},
		serve: (*API).connectSubscription},
	{method: "GET", path: "/api/v0/subscriptions/{id}/connect", op: "getConnect", action: run.ActAdmin,
		idDoc:   "A harness, such as claude. Another shape gets 404.",
		tag:     "Settings",
		summary: "Follow a connect",
		doc:     "The harness's latest login: running, connected or failed. While it runs, the links and one-time code it printed; nothing else it prints is shown. Once it ended, only its state and why it failed.",
		replies: []reply{ok(200, credentials.View{}, "The login."), fail(404, "No login was started for it since control started.")},
		serve:   (*API).getConnect},
	{method: "POST", path: "/api/v0/subscriptions/{id}/connect/input", op: "connectInput", action: run.ActAdmin,
		idDoc:   "A harness, such as claude. Another shape gets 404.",
		tag:     "Settings",
		summary: "Answer a login",
		doc:     "Send one line to the running login, such as the code the browser showed after signing in. A login still running 30 seconds after it is stopped: the connect fails with rejected set, as when the login says it did not take the code.",
		body:    ConnectInput{},
		replies: []reply{{status: 204, doc: "Sent.", empty: true}, badRequest, fail(409, "No login is running for it.")},
		serve:   (*API).connectInput},
	{method: "DELETE", path: "/api/v0/subscriptions/{id}/connect", op: "cancelConnect", action: run.ActAdmin,
		idDoc:   "A harness, such as claude. Another shape gets 404.",
		tag:     "Settings",
		summary: "Cancel a connect",
		doc:     "Stop the harness's running login. The connect then fails, with cancelled set; a new POST .../connect starts again. A token kept from an earlier connect stays. No body is read.",
		replies: []reply{{status: 204, doc: "Stopped.", empty: true}, badRequest, fail(404, noSubscriptions), fail(409, "No login is running for it.")},
		serve:   (*API).cancelConnect},
	{method: "DELETE", path: "/api/v0/subscriptions/{id}", op: "disconnectSubscription", action: run.ActAdmin,
		idDoc:   "A harness, such as claude. Another shape gets 404.",
		tag:     "Settings",
		summary: "Disconnect a subscription",
		doc:     "Forget the harness's token on control. Runners' calls on it are refused until it is connected again. No body is read.",
		replies: []reply{{status: 204, doc: "Removed.", empty: true}, badRequest, fail(404, noSubscriptions), storeFailed},
		serve:   (*API).disconnectSubscription},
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
			doc: "Keep the person's " + label + " on control, in place of any set before. It is kept beside the subscriptions, in control's data folder, " +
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
	err := a.cfg.Subscriptions.Store.SetKey(name, in.Key)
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
	a.forgetModels(name)
	if err := a.cfg.Subscriptions.Store.RemoveKey(name); err != nil {
		writeError(w, http.StatusInternalServerError, "the key could not be removed")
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
	names := make([]string, 0, len(m.Logins))
	for h := range m.Logins {
		names = append(names, h)
	}
	sort.Strings(names)
	plans := a.planUsage()
	for _, h := range names {
		st, err := m.Store.Status(h)
		if err != nil {
			st = credentials.Status{Harness: h}
		}
		s := SubscriptionState{Harness: h, Connected: st.Connected, ConnectedAt: st.ConnectedAt, ExpiresAt: st.ExpiresAt,
			Renews: st.Renews, Expired: st.Expired, Error: st.Error}
		if v, ok := m.View(h); ok {
			s.Connect = &v
		}
		if st.Connected {
			s.Usage = usageOf(plans, h, credentials.ConnectionOf(*st.ConnectedAt))
			known := len(s.Usage) > 0
			s.UsageKnown = &known
		}
		out.Subscriptions = append(out.Subscriptions, s)
	}
	// A key file that cannot be read shows as not set: a turn then says why.
	// openrouter is one of the names, so it is in api_keys like the rest.
	out.APIKeys = map[string]credentials.KeyStatus{}
	for _, name := range credentials.KeyNames {
		out.APIKeys[name], _ = m.Store.KeyStatus(name)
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

// listPlanUsage is the usage of listSubscriptions, of the connected
// subscriptions only. A status that cannot be read shows as not connected,
// as in the list.
func (a *API) listPlanUsage(w http.ResponseWriter, r *http.Request) {
	m := a.cfg.Subscriptions
	if m == nil {
		writeError(w, http.StatusNotFound, noSubscriptions)
		return
	}
	out := PlanUsageList{Subscriptions: []SubscriptionUsage{}}
	names := make([]string, 0, len(m.Logins))
	for h := range m.Logins {
		names = append(names, h)
	}
	sort.Strings(names)
	plans := a.planUsage()
	for _, h := range names {
		st, err := m.Store.Status(h)
		if err != nil || !st.Connected {
			continue
		}
		u := usageOf(plans, h, credentials.ConnectionOf(*st.ConnectedAt))
		if u == nil {
			u = []PlanReading{}
		}
		out.Subscriptions = append(out.Subscriptions, SubscriptionUsage{Harness: h, Usage: u, UsageKnown: len(u) > 0})
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) connectSubscription(w http.ResponseWriter, r *http.Request, id string) {
	if !noBody(w, r) {
		return
	}
	if a.cfg.Subscriptions == nil {
		writeError(w, http.StatusNotFound, noSubscriptions)
		return
	}
	v, err := a.cfg.Subscriptions.Connect(id)
	var missing *credentials.Missing
	switch {
	case errors.Is(err, credentials.ErrNoLogin):
		writeError(w, http.StatusNotFound, "control has no login for "+id+"'s subscription")
	case errors.As(err, &missing):
		// Fixed wording: the program's name and control's PATH.
		writeError(w, http.StatusInternalServerError, missing.Why)
	case err != nil:
		writeError(w, http.StatusInternalServerError, "the login could not be started: is the harness's program on control's PATH?")
	default:
		writeJSON(w, http.StatusAccepted, v)
	}
}

func (a *API) getConnect(w http.ResponseWriter, r *http.Request, id string) {
	if a.cfg.Subscriptions == nil {
		writeError(w, http.StatusNotFound, noSubscriptions)
		return
	}
	v, ok := a.cfg.Subscriptions.View(id)
	if !ok {
		writeError(w, http.StatusNotFound, "no login was started for "+id+" since control started")
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (a *API) connectInput(w http.ResponseWriter, r *http.Request, id string) {
	if a.cfg.Subscriptions == nil {
		writeError(w, http.StatusNotFound, noSubscriptions)
		return
	}
	var in ConnectInput
	if !decodeObject(r, &in) || len(in.Line) > 4096 {
		writeError(w, http.StatusBadRequest, "the body must be one JSON object with line, at most 4 KiB")
		return
	}
	if err := a.cfg.Subscriptions.Input(id, in.Line); err != nil {
		writeError(w, http.StatusConflict, "no login is running for "+id)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) cancelConnect(w http.ResponseWriter, r *http.Request, id string) {
	if !noBody(w, r) {
		return
	}
	if a.cfg.Subscriptions == nil {
		writeError(w, http.StatusNotFound, noSubscriptions)
		return
	}
	if err := a.cfg.Subscriptions.Cancel(id); err != nil {
		writeError(w, http.StatusConflict, "no login is running for "+id)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) disconnectSubscription(w http.ResponseWriter, r *http.Request, id string) {
	if !noBody(w, r) {
		return
	}
	if a.cfg.Subscriptions == nil {
		writeError(w, http.StatusNotFound, noSubscriptions)
		return
	}
	if err := a.cfg.Subscriptions.Store.Remove(id); err != nil {
		writeError(w, http.StatusInternalServerError, "the subscription could not be removed")
		return
	}
	w.WriteHeader(http.StatusNoContent)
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

// usageOf is harness's readings of its current connect among plans,
// shortest window first. A reading of an earlier connect is left out, even
// one stored after the new connect (its call was on the way): it may be
// another account's.
func usageOf(plans []event.Event, harness, connection string) []PlanReading {
	var out []PlanReading
	for _, e := range plans {
		p := e.Plan
		if p.Subscription != harness || p.Connection != connection {
			continue
		}
		out = append(out, PlanReading{Window: p.Window, WindowMinutes: p.WindowMinutes, UsedPercent: p.UsedPercent,
			ResetsAt: p.ResetsAt, Status: p.Status, ReadAt: e.Time})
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
