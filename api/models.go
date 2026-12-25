package api

// GET /api/v0/harnesses/{id}/models: the models a harness's access can use
// now, from each source's own data (package models). The agent form offers
// them; a typed name is still accepted, and no model is still the tool's own
// default.

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/models"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// ModelList is the answer to GET /api/v0/harnesses/{id}/models.
type ModelList struct {
	Harness string `json:"harness" doc:"The harness."`
	Access  string `json:"access" doc:"The access: subscription, openrouter, api or a provider (xai)."`
	models.List
}

// ModelSources is how control reads each list (Config.Models). Every field
// may be nil: that source then has no list.
type ModelSources struct {
	Cache  *models.Cache
	Client *http.Client
	// OpenRouterBase is OpenRouter's API, such as https://openrouter.ai/api.
	OpenRouterBase string
	// APIBase is each vendor API of access "api", by its key's name
	// (harness.APIKey.Name), such as https://api.anthropic.com.
	APIBase map[string]string
	// ProviderBase is each configured Chat Completions provider's model
	// catalog endpoint, by registry name. It is deployment-owned; an agent
	// or request cannot choose an upstream host.
	ProviderBase map[string]string
	// Secrets is control's secret store: a list-models call with a key is
	// sent by the store with the secret model/<name> on it
	// (credentials.Call), so control never reads the key. Nil: no call
	// with a key. OpenRouter's list is read without one when none is set.
	Secrets credentials.Store
	// KeyListed runs the unmodified harness in a clean home of its own so it
	// prints the models it takes on an API key, with a placeholder key and
	// no call (harness.KeyModelLister), and returns what it printed, for
	// models.Lines. Errors are fixed wording.
	KeyListed func(ctx context.Context, harness string) ([]byte, error)
}

var modelsRoute = route{method: "GET", path: "/api/v0/harnesses/{id}/models", op: "listModels", level: policy.Read, in: inNone, res: policy.Model,
	idDoc:   "A harness, such as claude. Another shape gets 404.",
	tag:     "Agents",
	summary: "List a harness's models",
	doc: "The models a harness can use now on an access, for a form that saves an agent, from each source's own data. " +
		"access openrouter: OpenRouter's tool-capable route inventory, selected from /models/user when its secret key is set and from /models otherwise. The public inventory is also read for exact expiration_date exclusions, so account guardrails cannot hide a global expiration. " +
		"access subscription: the runner on each machine reads the signed-in tool's own catalog during its normal machine probe and reports only validated model IDs; available_on shows which runners reported each one. Control never runs the user's CLI or reads its sign-in. The saved Agent is not machine-bound, so choose an ID available on every runner that may execute it. Claude Code uses its documented moving aliases because its subscription does not expose a separate control-readable catalog. " +
		"access api: control lists models using the vendor's own API and the secret model/<name>, sent by the credential store without exposing the key to control. Anthropic lifecycle[]=active, OpenAI shutdown_date and Google's exact Gemini Developer API deprecations are separate vendor-specific rules; none is applied to the other APIs, Antigravity, Vertex or OpenRouter by namespace guess. Antigravity uses its own agy models command because its accepted IDs are not the same as the full Gemini Developer API list. " +
		"access xai: xAI's authenticated /v1/language-models catalog, including exact IDs, aliases and supported metadata. " +
		"Provider and API-key catalogs are cached for at most an hour and fetched again with refresh=true. A catalog refresh failure clears an expired selectable snapshot instead of serving stale IDs. If policy forbids refresh, a still-fresh snapshot may be returned without a vendor call; an expired snapshot is shown as empty with a fixed stale-catalog reason. Subscription catalogs refresh on the runner's normal probe schedule. " +
		"The route is a read; the vendor call it makes is the action refreshModels, at level write, so a token that may not start turns gets the list kept, or none, and no call. " +
		"An agent may still name a model the list lacks, and one that names none uses the tool's own default.",
	query: []param{{name: "access", required: true, doc: "subscription, openrouter, api or a provider (xai). Required."},
		{name: "refresh", doc: "true fetches the list again now, rather than the one kept within the hour. A plan's list comes from the runners' reports or a fixed list, which refresh does not change."}},
	replies: []reply{ok(200, ModelList{}, "The models, or none with why."), fail(400, "No access was named."), fail(404, "No such harness, or it offers no such access.")},
	at:      atNothing,
	serve:   (*API).listModels}

// outsideLimit bounds what control asks a service outside while a person
// waits for the reply: a vendor's models, and the tools of an integration
// being added or given another secret. Never a turn's own call.
const outsideLimit = 30 * time.Second

// outside is ctx, ended past outsideLimit.
func (a *API) outside(ctx context.Context) (context.Context, context.CancelFunc) {
	if a.limit != nil {
		return a.limit(ctx, outsideLimit)
	}
	return context.WithTimeout(ctx, outsideLimit)
}

func (a *API) listModels(w http.ResponseWriter, r *http.Request, id string) {
	h, ok := harness.Get(id)
	q := r.URL.Query()
	access := q.Get("access")
	if access == "" {
		writeError(w, http.StatusBadRequest, "access is required: subscription, openrouter, api or a provider (xai)")
		return
	}
	if !ok || !harness.Offers(h.Info(), access) {
		writeError(w, http.StatusNotFound, "no such harness, or it offers no such access")
		return
	}
	// The vendor call, on refresh=true or a list not fetched within the
	// hour, is its own action, refreshModels, at level write
	// (DESIGN_policy.md section 4), decided here: the route is a
	// read, and a caller whose policy refuses refreshModels gets what is
	// kept, with no call. A refresh it asked for and was refused is
	// recorded as action.refused.
	c := callerOf(r)
	f := fetchAs{refresh: q.Get("refresh") == "true"}
	ask := policy.Ask{Action: refreshModels, On: policy.Every(policy.Model)}
	if d := c.Decide(ask); !d.Allow {
		f.never = true
		if f.refresh {
			a.recordRefusal(c, ask, d)
		}
	}
	ctx, cancel := a.outside(r.Context())
	defer cancel()
	writeJSON(w, http.StatusOK, ModelList{Harness: id, Access: access, List: a.modelList(ctx, h, access, f)})
}

// refreshModels is the action of the vendor call of a models list, at
// level write (policy.ActionLevel).
const refreshModels = "refreshModels"

// fetchAs is how a models list may be fetched: again now (refresh), or
// never, only what is kept (a caller without refreshModels).
type fetchAs struct{ refresh, never bool }

// get is the list kept under key in c, fetched by fetch as f allows.
func (f fetchAs) get(c *models.Cache, key, source string, fetch func() ([]models.Model, error)) models.List {
	if f.never {
		return c.Kept(key, source)
	}
	return c.Get(key, source, f.refresh, fetch)
}

// getFresh is for catalogs where a stale fallback could re-offer a model
// after the provider has announced its deprecation. Policy-denied callers
// still receive only the kept snapshot and never cause an upstream request.
func (f fetchAs) getFresh(c *models.Cache, key, source string, fetch func() ([]models.Model, error)) models.List {
	if f.never {
		return c.KeptFresh(key, source)
	}
	return c.GetFresh(key, source, f.refresh, fetch)
}

func (f fetchAs) getFreshCatalog(c *models.Cache, key, source string, fetch func() (models.List, error)) models.List {
	if f.never {
		return c.KeptFresh(key, source)
	}
	return c.GetFreshCatalog(key, source, f.refresh, fetch)
}

// modelList is h's list on access.
func (a *API) modelList(ctx context.Context, h harness.Harness, access string, f fetchAs) models.List {
	info := h.Info()
	src := a.cfg.Models
	none := func(source, why string) models.List {
		return models.List{Models: []models.Model{}, Source: source, Error: why}
	}
	if src == nil || src.Cache == nil {
		return none("", "this service lists no models")
	}
	client := src.Client
	if client == nil {
		client = http.DefaultClient
	}
	switch access {
	case agents.OpenRouter:
		if src.OpenRouterBase == "" {
			return none(models.FromAPI, "this service lists no OpenRouter models")
		}
		// When a key is configured, the credential store sends it directly
		// to OpenRouter and the account catalog is selected. Without one, use
		// the public catalog. The key itself is never read by control.
		do, account, why := src.openRouterDo(client)
		if why != "" {
			return none(models.FromAPI, why)
		}
		return f.getFreshCatalog(src.Cache, "openrouter", models.FromAPI, func() (models.List, error) {
			return models.OpenRouterCatalog(ctx, client, do, src.OpenRouterBase, account)
		})
	case agents.API:
		return a.apiKeyModels(ctx, client, h, f)
	}
	// A provider owns its catalog protocol. It is not a list of hardcoded
	// starter IDs: the source returns only models it currently exposes.
	if p, ok := harness.ProviderOf(access); ok {
		if p.Catalog != "" && src.ProviderBase[p.Name] != "" {
			var do models.Do = client.Do
			if p.Key != "" {
				var hasKey bool
				do, hasKey = src.withKey(client, p.Key, "", src.ProviderBase[p.Name])
				if !hasKey {
					return none(models.FromProvider, "set your "+p.KeyLabel+" as the secret model/"+p.Key+" (PUT /api/v0/secrets/model/"+p.Key+")")
				}
			}
			return f.getFresh(src.Cache, "provider/"+p.Name, models.FromProvider, func() ([]models.Model, error) {
				return models.Provider(ctx, do, p.Catalog, src.ProviderBase[p.Name])
			})
		}
		return models.List{Models: models.IDs(p.Models), Source: models.FromFixed}
	}
	// A plan (the tool's own login): what a runner found in the tool's
	// own models cache (Info.ModelsCache), else the entry's fixed
	// list. Control runs no CLI for it since 0.6.11.
	if info.ModelsCache != "" || len(info.ModelsArgs) > 0 {
		catalog, at := a.reportedModels(ctx, info.Name)
		return models.ReportedModels(catalog, at, "no runner has reported "+info.Label+"'s current models yet; the list is read on the machine where the CLI and subscription are installed")
	}
	for _, ac := range info.Access {
		if ac.Kind == harness.Subscription {
			return models.Fixed(ac.Models)
		}
	}
	return none(models.FromFixed, "")
}

// openRouterDo distinguishes an absent key (public catalog) from a key whose
// status cannot be trusted (no catalog). A stored but unusable or unreadable
// credential must never silently downgrade an account-scoped request to the
// public list. When set, the key is still sent only through the secret store.
func (src *ModelSources) openRouterDo(client *http.Client) (models.Do, bool, string) {
	if client == nil {
		client = http.DefaultClient
	}
	if src.Secrets == nil {
		return client.Do, false, ""
	}
	name, err := credentials.ModelKey(credentials.AccessOpenRouter)
	if err != nil {
		return nil, false, "the OpenRouter key name could not be checked"
	}
	status, err := src.Secrets.Status(name)
	if err != nil {
		return nil, false, "the OpenRouter key status could not be checked"
	}
	if status.Unusable {
		return nil, false, "the OpenRouter key on control is unusable; set it again before refreshing the catalog"
	}
	if !status.Set {
		return client.Do, false, ""
	}
	do, ok := src.withKey(client, credentials.AccessOpenRouter, "", src.OpenRouterBase)
	if !ok {
		return nil, false, "the OpenRouter key on control could not be used; set it again before refreshing the catalog"
	}
	return do, true, ""
}

// reportedModels are the model names the newest report of harness's models
// cache holds, from the runners seen within queue.RunnerFresh, and when it
// was read.
func (a *API) reportedModels(ctx context.Context, name string) ([]models.Model, time.Time) {
	runners, err := a.reportedRunners(ctx)
	if err != nil {
		return nil, time.Time{}
	}
	return aggregateReportedModels(runners, name, a.cfg.Now())
}

// aggregateReportedModels joins a subscription catalog only from recent
// model reads. A runner heartbeat can stay fresh while a specific CLI's
// model command keeps failing; its old ModelsAt must not make that model
// list appear current indefinitely. The one-hour limit matches API/provider
// catalog freshness.
func aggregateReportedModels(runners []queue.Runner, name string, now time.Time) ([]models.Model, time.Time) {
	type reportedOn struct {
		names []string
	}
	byID := map[string]*reportedOn{}
	var at time.Time
	for _, rn := range runners {
		if rn.Caps == nil {
			continue
		}
		for _, rep := range rn.Caps.CLIs {
			if rep.Name != name || rep.ModelsAt == nil || now.Sub(*rep.ModelsAt) >= models.MaxAge {
				continue
			}
			if rep.ModelsAt.After(at) {
				at = *rep.ModelsAt
			}
			for _, id := range rep.Models {
				entry := byID[id]
				if entry == nil {
					entry = &reportedOn{}
					byID[id] = entry
				}
				if !slices.Contains(entry.names, rn.Name) {
					entry.names = append(entry.names, rn.Name)
				}
			}
		}
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]models.Model, 0, len(ids))
	for _, id := range ids {
		out = append(out, models.Model{ID: id, AvailableOn: byID[id].names})
	}
	return out, at
}

// apiKeyModels is the list of h's access "api": its vendor's list-models
// call with its key, the secret model/<name>, or, for a harness that takes only the
// models it knows (harness.KeyModelLister), its own listing. With no key set
// there is no call and no list.
func (a *API) apiKeyModels(ctx context.Context, client *http.Client, h harness.Harness, f fetchAs) models.List {
	info := h.Info()
	k := info.APIKey
	src := a.cfg.Models
	none := func(why string) models.List {
		return models.List{Models: []models.Model{}, Source: models.FromAPI, Error: why}
	}
	if k == nil || src.APIBase[k.Name] == "" || src.Secrets == nil {
		return none("this service lists no models for " + info.Label + " on an API key")
	}
	do, ok := src.withKey(client, k.Name, k.Header, src.APIBase[k.Name])
	if !ok {
		return none("set your " + k.Label + " as the secret model/" + k.Name + " (PUT /api/v0/secrets/model/" + k.Name + ")")
	}
	if _, own := h.(harness.KeyModelLister); own {
		if src.KeyListed == nil {
			return models.List{Models: []models.Model{}, Source: models.FromCommand, Error: "this service runs no harness to list its models"}
		}
		return f.getFresh(src.Cache, "key-own/"+info.Name, models.FromCommand, func() ([]models.Model, error) {
			out, err := src.KeyListed(ctx, info.Name)
			if err != nil {
				return nil, err
			}
			return models.Lines(out), nil
		})
	}
	list := models.OpenAI
	switch k.Format {
	case harness.FormatAnthropic:
		list = models.Anthropic
	case harness.FormatGemini:
		list = models.Gemini
	}
	base := src.APIBase[k.Name]
	return f.getFresh(src.Cache, keyModels(k.Name), models.FromAPI, func() ([]models.Model, error) {
		return list(ctx, do, base)
	})
}

// withKey sends a list-models call with the model key named name on it, in
// header ("" for a bearer), through the store: the call goes once, to base's
// host only, and follows no redirect, so the key goes nowhere else. Not ok:
// no key is set, or it cannot be read.
func (src *ModelSources) withKey(client *http.Client, name, header, base string) (models.Do, bool) {
	n, err := credentials.ModelKey(name)
	u, uerr := url.Parse(base)
	if err != nil || uerr != nil || u.Host == "" || src.Secrets == nil {
		return nil, false
	}
	if st, err := src.Secrets.Status(n); err != nil || !st.Set {
		return nil, false
	}
	// The store sends through a Sender of its own, never the client's
	// transport. The request's context bounds the call: the list route's
	// own limit (listModels).
	via := credentials.NewSender(credentials.SenderOptions{})
	return func(req *http.Request) (*http.Response, error) {
		var resp *http.Response
		err := src.Secrets.Use(n, credentials.Call{Req: req, Host: u.Host, Header: header, Via: via, Reply: &resp})
		if err != nil {
			if resp != nil && resp.Body != nil {
				resp.Body.Close()
			}
			return nil, err
		}
		if resp == nil {
			return nil, models.ErrUnreachable
		}
		return resp, nil
	}, true
}

// keyModels is the cache key of the list fetched with the key named name.
func keyModels(name string) string {
	if name == credentials.AccessOpenRouter {
		return "openrouter"
	}
	return "key/" + name
}

// forgetModels drops the list fetched with the key named name: it was
// replaced or removed.
func (a *API) forgetModels(name string) {
	if a.cfg.Models != nil && a.cfg.Models.Cache != nil {
		a.cfg.Models.Cache.Forget(keyModels(name))
		// Provider catalogs have their own protocol cache key. A replaced or
		// removed provider credential must invalidate that snapshot too.
		a.cfg.Models.Cache.Forget("provider/" + name)
	}
}
