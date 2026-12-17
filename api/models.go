package api

// GET /api/v0/harnesses/{id}/models: the models a harness's access can use
// now, from each source's own data (package models). The agent form offers
// them; a typed name is still accepted, and no model is still the tool's own
// default.

import (
	"context"
	"github.com/staysup/agentbus/run"
	"net/http"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/models"
)

// ModelList is the answer to GET /api/v0/harnesses/{id}/models.
type ModelList struct {
	Harness string `json:"harness" doc:"The harness."`
	Access  string `json:"access" doc:"The access: subscription, openrouter, api or a provider (xai, local)."`
	models.List
}

// ModelSources is how control reads each list (Config.Models). Every field
// may be nil: that source then has no list.
type ModelSources struct {
	Cache  *models.Cache
	Client *http.Client
	// OpenRouterBase is OpenRouter's API, such as https://openrouter.ai/api.
	OpenRouterBase string
	// OpenRouterKey is the OpenRouter key an agent of control would get: the
	// one set in Settings, or the default variable's. "" lists without one.
	OpenRouterKey func() string
	// APIBase is each vendor API of access "api", by the key's name in
	// Settings (harness.APIKey.Name), such as https://api.anthropic.com.
	APIBase map[string]string
	// APIKey is the key of that name set in Settings, or "" when none is.
	APIKey func(name string) string
	// LocalBase is a local model endpoint's OpenAI-compatible base, such as
	// http://127.0.0.1:11434/v1 (AGENTBUS_LOCAL_MODEL_URL). "" is no
	// endpoint: the local provider's list then says so.
	LocalBase string
	// KeyListed runs the unmodified harness in a clean home of its own so it
	// prints the models it takes on an API key, with a placeholder key and
	// no call (harness.KeyModelLister), and returns what it printed, for
	// models.Lines. Errors are fixed wording.
	KeyListed func(ctx context.Context, harness string) ([]byte, error)
}

var modelsRoute = route{method: "GET", path: "/api/v0/harnesses/{id}/models", op: "listModels", action: run.ActRead,
	idDoc:   "A harness, such as claude. Another shape gets 404.",
	tag:     "Agents",
	summary: "List a harness's models",
	doc: "The models a harness can use now on an access, for a form that saves an agent, from each source's own data. " +
		"access openrouter: OpenRouter's list-models call, made by control with the OpenRouter key. " +
		"access subscription (the tool's own login on the machine that runs the turn): for a tool that keeps a models cache (codex), the newest list a runner read from that cache and reported (source runner): each runner reads it in its machine's home when it starts and on each probe after, and after each turn of the tool; or none, with why, while no runner has found one: an agent that names no model then uses the tool's own default; " +
		"for the others the entry's fixed list: claude's aliases opus, sonnet and haiku (always the newest of each), agy's Gemini models. Control runs no CLI and holds no login for this list. " +
		"access api: the vendor's list-models call, made by control with the key set in Settings; for agy, whose --model takes only the models agy knows, not the Gemini API's whole list, " +
		"agy's own agy models instead, run unmodified on control in a clean home of its own with the Gemini provider and a placeholder key, which makes no call. " +
		"access xai (a provider): the models AgentBus offers first for it (source fixed), with no call; any other xAI model id is accepted. " +
		"access local (a provider with no key, a local model endpoint): the endpoint's own list-models call, made by control with no key, and any model id is accepted; with no endpoint set, none with why. " +
		"No subscription's own endpoint is called by AgentBus. A fetched list is kept with the time it was fetched and fetched again at most once an hour, or now with refresh=true; refresh changes nothing for a runner's report or a fixed list. " +
		"An agent may still name a model the list lacks, and one that names none uses the tool's own default.",
	query: []param{{name: "access", required: true, doc: "subscription, openrouter, api or a provider (xai, local). Required."},
		{name: "refresh", doc: "true fetches the list again now, rather than the one kept within the hour. A plan's list comes from the runners' reports or a fixed list, which refresh does not change."}},
	replies: []reply{ok(200, ModelList{}, "The models, or none with why."), fail(400, "No access was named."), fail(404, "No such harness, or it offers no such access.")},
	at:      atNothing,
	serve:   (*API).listModels}

func (a *API) listModels(w http.ResponseWriter, r *http.Request, id string) {
	h, ok := harness.Get(id)
	q := r.URL.Query()
	access := q.Get("access")
	if access == "" {
		writeError(w, http.StatusBadRequest, "access is required: subscription, openrouter, api or a provider (xai, local)")
		return
	}
	if !ok || !harness.Offers(h.Info(), access) {
		writeError(w, http.StatusNotFound, "no such harness, or it offers no such access")
		return
	}
	refresh := q.Get("refresh") == "true"
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, ModelList{Harness: id, Access: access, List: a.modelList(ctx, h, access, refresh)})
}

// modelList is h's list on access.
func (a *API) modelList(ctx context.Context, h harness.Harness, access string, refresh bool) models.List {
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
		key := ""
		if src.OpenRouterKey != nil {
			key = src.OpenRouterKey()
		}
		return src.Cache.Get("openrouter", models.FromAPI, refresh, func() ([]models.Model, error) {
			return models.OpenRouter(ctx, client, src.OpenRouterBase, key)
		})
	case agents.API:
		return a.apiKeyModels(ctx, client, h, refresh)
	}
	// A provider: the models it offers first (harness.Providers); any other
	// id is accepted. The local provider (a local model endpoint, Local)
	// lists its endpoint's own models instead, and a typed id is still
	// accepted.
	if p, ok := harness.ProviderOf(access); ok {
		if p.Local {
			return a.localModels(ctx, client, refresh)
		}
		list := make([]models.Model, len(p.Models))
		for i, id := range p.Models {
			list[i] = models.Model{ID: id}
		}
		return models.List{Models: list, Source: models.FromFixed}
	}
	// A plan (the tool's own login): what a runner found in the tool's
	// own models cache (Info.ModelsCache), else the entry's fixed
	// list. Control runs no CLI for it since 0.6.11.
	if info.ModelsCache != "" {
		ids, at := a.reportedModels(ctx, info.Name)
		return models.Reported(ids, at, "no runner has reported "+info.Label+"'s models yet: leave the model empty to use "+info.Label+"'s own default")
	}
	for _, ac := range info.Access {
		if ac.Kind == harness.Subscription {
			return models.Fixed(ac.Models)
		}
	}
	return none(models.FromFixed, "")
}

// localModels are the models of a local model endpoint (the local provider):
// its endpoint's own list call, made by control, with no key. With no
// endpoint set the list says so; while the endpoint is down, the newest kept
// list and why stand (models.Cache), and a typed model id is still accepted.
func (a *API) localModels(ctx context.Context, client *http.Client, refresh bool) models.List {
	src := a.cfg.Models
	if src.LocalBase == "" {
		return models.List{Models: []models.Model{}, Source: models.FromAPI, Error: credentials.LocalNotSet}
	}
	return src.Cache.Get("local", models.FromAPI, refresh, func() ([]models.Model, error) {
		return models.Local(ctx, client, src.LocalBase)
	})
}

// reportedModels are the model names the newest report of harness's models
// cache holds, from the runners seen within queue.RunnerFresh, and when it
// was read.
func (a *API) reportedModels(ctx context.Context, name string) ([]string, time.Time) {
	runners, err := a.reportedRunners(ctx)
	if err != nil {
		return nil, time.Time{}
	}
	var ids []string
	var at time.Time
	for _, rn := range runners {
		for _, rep := range rn.Caps.CLIs {
			if rep.Name == name && rep.ModelsAt != nil && rep.ModelsAt.After(at) && len(rep.Models) > 0 {
				ids, at = rep.Models, *rep.ModelsAt
			}
		}
	}
	return ids, at
}

// apiKeyModels is the list of h's access "api": its vendor's list-models
// call with the key set in Settings, or, for a harness that takes only the
// models it knows (harness.KeyModelLister), its own listing. With no key set
// there is no call and no list.
func (a *API) apiKeyModels(ctx context.Context, client *http.Client, h harness.Harness, refresh bool) models.List {
	info := h.Info()
	k := info.APIKey
	src := a.cfg.Models
	none := func(why string) models.List {
		return models.List{Models: []models.Model{}, Source: models.FromAPI, Error: why}
	}
	if k == nil || src.APIBase[k.Name] == "" || src.APIKey == nil {
		return none("this service lists no models for " + info.Label + " on an API key")
	}
	key := src.APIKey(k.Name)
	if key == "" {
		return none("set your " + k.Label + " in Settings (Keys)")
	}
	if _, own := h.(harness.KeyModelLister); own {
		if src.KeyListed == nil {
			return models.List{Models: []models.Model{}, Source: models.FromCommand, Error: "this service runs no harness to list its models"}
		}
		return src.Cache.Get("key-own/"+info.Name, models.FromCommand, refresh, func() ([]models.Model, error) {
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
	return src.Cache.Get(keyModels(k.Name), models.FromAPI, refresh, func() ([]models.Model, error) {
		return list(ctx, client, base, key)
	})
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
	}
}
