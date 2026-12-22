package api

// GET /api/v0/harnesses/{id}/models: the models a harness's access can use
// now, from each source's own data (package models). The agent form offers
// them; a typed name is still accepted, and no model is still the tool's own
// default.

import (
	"context"
	"github.com/staysup/agentbus/run"
	"net/http"
	"net/url"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/models"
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

var modelsRoute = route{method: "GET", path: "/api/v0/harnesses/{id}/models", op: "listModels", action: run.ActRead,
	idDoc:   "A harness, such as claude. Another shape gets 404.",
	tag:     "Agents",
	summary: "List a harness's models",
	doc: "The models a harness can use now on an access, for a form that saves an agent, from each source's own data. " +
		"access openrouter: OpenRouter's list-models call, made by control with the OpenRouter key. " +
		"access subscription (the tool's own login on the machine that runs the turn): for a tool that keeps a models cache (codex), the newest list a runner read from that cache and reported (source runner): each runner reads it in its machine's home when it starts and on each probe after, and after each turn of the tool; or none, with why, while no runner has found one: an agent that names no model then uses the tool's own default; " +
		"for the others the entry's fixed list: claude's aliases opus, sonnet and haiku (always the newest of each), agy's Gemini models. Control runs no CLI and holds no login for this list. " +
		"access api: the vendor's list-models call, made by control with the key, the secret model/<name> (sent by the secret store, which control never reads it from); for agy, whose --model takes only the models agy knows, not the Gemini API's whole list, " +
		"agy's own agy models instead, run unmodified on control in a clean home of its own with the Gemini provider and a placeholder key, which makes no call. " +
		"access xai (a provider): the models AgentBus offers first for it (source fixed), with no call; any other xAI model id is accepted. " +
		"No subscription's own endpoint is called by AgentBus. A fetched list is kept with the time it was fetched and fetched again at most once an hour, or now with refresh=true; refresh changes nothing for a runner's report or a fixed list. " +
		"An agent may still name a model the list lacks, and one that names none uses the tool's own default.",
	query: []param{{name: "access", required: true, doc: "subscription, openrouter, api or a provider (xai). Required."},
		{name: "refresh", doc: "true fetches the list again now, rather than the one kept within the hour. A plan's list comes from the runners' reports or a fixed list, which refresh does not change."}},
	replies: []reply{ok(200, ModelList{}, "The models, or none with why."), fail(400, "No access was named."), fail(404, "No such harness, or it offers no such access.")},
	at:      atNothing,
	serve:   (*API).listModels}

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
		// OpenRouter's list needs no key: with none set it is read
		// without one.
		do, ok := src.withKey(client, credentials.AccessOpenRouter, "", src.OpenRouterBase)
		if !ok {
			do = client.Do
		}
		return src.Cache.Get("openrouter", models.FromAPI, refresh, func() ([]models.Model, error) {
			return models.OpenRouter(ctx, do, src.OpenRouterBase)
		})
	case agents.API:
		return a.apiKeyModels(ctx, client, h, refresh)
	}
	// A provider: the models it offers first (harness.Providers); any other
	// id is accepted.
	if p, ok := harness.ProviderOf(access); ok {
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
// call with its key, the secret model/<name>, or, for a harness that takes only the
// models it knows (harness.KeyModelLister), its own listing. With no key set
// there is no call and no list.
func (a *API) apiKeyModels(ctx context.Context, client *http.Client, h harness.Harness, refresh bool) models.List {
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
	}
}
