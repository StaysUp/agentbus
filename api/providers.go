package api

// The custom OpenAI-compatible providers (settings/providers.go): add, change
// and remove one, and list them. A provider is an access kind like xai: an
// OpenCode agent names it, its child holds only a stand-in, and control's
// relay adds the provider's key (the secret model/<name>, optional) and
// records the call. The key is never here, and a value never is: a provider
// holds a base URL and a label, and the models it last offered or the person
// listed.
//
// A change refreshes what control serves from the provider list: the harness
// registry an agent's check and the harnesses route read, the relay's
// upstreams and the /p/ gateways (cmd, through Config.ProvidersChanged), and
// the cached model lists of that provider (this file). A runner learns the
// same list with its settings per turn and needs no call.

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/settings"
)

// ProviderList is GET /api/v0/providers.
type ProviderList struct {
	Providers []settings.Provider `json:"providers" doc:"The person's custom providers, by name. Each holds its label, its API base (above /v1) and the models it last offered or the person listed; never a key, which is a secret (PUT /api/v0/secrets/model/{name}) and may be unset."`
}

// ProviderInput is the body of PUT /api/v0/providers/{name}: the provider's
// label and base URL, optionally the key its calls get, and optionally the
// person's own model list.
type ProviderInput struct {
	Label  string   `json:"label" doc:"Its name for a screen, such as Ollama. One line, not empty."`
	URL    string   `json:"url" doc:"Its API base, above /v1, such as http://localhost:11434. Calls go to <url>/v1/chat/completions and the list to <url>/v1/models; http or https with a host. A provider with a key must use https; http is only for a local provider with no key."`
	Models []string `json:"models,omitempty" doc:"The person's own model ids, used when the provider's own list cannot be read. Empty: control reads <url>/v1/models, and any model id is still accepted."`
	Secret string   `json:"secret,omitempty" doc:"The key the provider's calls get, kept as the secret model/<name> (PUT /api/v0/secrets/model/<name>). Optional: unset sends no credential, and a local provider such as Ollama needs none. The value is never shown, logged or recorded."`
}

// providerStore is a settings store that keeps providers: control's database.
// A runner's settings are the server's and keep none, so those answer 404.
type providerStore interface {
	settings.Store
	Providers() ([]settings.Provider, error)
	SetProvider(settings.Provider) error
	RemoveProvider(name string) error
}

// providerStoreOf is r's store written by r's actor, so a provider change
// names who made it in its settings.changed event, as a settings change does.
// False when this service keeps no providers of its own.
func (a *API) providerStore(r *http.Request) (providerStore, bool) {
	if a.cfg.Settings == nil {
		return nil, false
	}
	s, ok := settings.As(a.cfg.Settings, actorOf(r)).(providerStore)
	return s, ok
}

// providerList reads control's providers. It returns false when this service
// keeps no providers (nil error), and a non-nil error when the read itself
// failed, so callers can tell an unsupported store apart from a database
// failure instead of treating both as "no providers".
func (a *API) providerList() ([]settings.Provider, bool, error) {
	if a.cfg.Settings == nil {
		return nil, false, nil
	}
	s, ok := a.cfg.Settings.(interface {
		Providers() ([]settings.Provider, error)
	})
	if !ok {
		return nil, false, nil
	}
	eps, err := s.Providers()
	if err != nil {
		return nil, false, err
	}
	return eps, true, nil
}

// providerKeyNeedsHTTPS is the fixed wording when a provider that has or will
// get a key is given a plain http URL.
const providerKeyNeedsHTTPS = "provider url scheme must be https when a key is set"

// providerOnHTTP says raw is an http URL.
func providerOnHTTP(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && strings.EqualFold(u.Scheme, "http")
}

// providerNamed finds name in eps.
func providerNamed(eps []settings.Provider, name string) (settings.Provider, bool) {
	for _, e := range eps {
		if e.Name == name {
			return e, true
		}
	}
	return settings.Provider{}, false
}

// withProvider is eps with e replacing the provider of its name, sorted by
// name as the settings store lists them.
func withProvider(eps []settings.Provider, e settings.Provider) []settings.Provider {
	out := make([]settings.Provider, 0, len(eps)+1)
	out = append(out, e)
	for _, old := range eps {
		if old.Name != e.Name {
			out = append(out, old)
		}
	}
	slices.SortFunc(out, func(a, b settings.Provider) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// withoutProvider is eps without the provider named name.
func withoutProvider(eps []settings.Provider, name string) []settings.Provider {
	out := make([]settings.Provider, 0, len(eps))
	for _, e := range eps {
		if e.Name != name {
			out = append(out, e)
		}
	}
	return out
}

// providerChanged forgets the model lists cached for one provider and tells
// control to rebuild what it serves from the provider list: the harness
// registry, the relay upstreams and the /p/ gateways. Nil on a service with no
// provider registry (a runner's own API, or a test without the hook): the
// runner reads the providers per turn and control's relay reads them per call.
func (a *API) providerChanged(eps []settings.Provider, name string) {
	if a.cfg.Models != nil && a.cfg.Models.Cache != nil {
		// The list of this provider is stale whether it changed or not: its
		// base URL or its key did, so read it again.
		a.cfg.Models.Cache.Forget(providerCachePrefix(name))
	}
	if a.cfg.ProvidersChanged != nil {
		a.cfg.ProvidersChanged(eps)
	}
}

var providerRoutes = []route{
	{method: "GET", path: "/api/v0/providers", op: "listProviders", level: policy.Read, in: inNone,
		tag:     "Settings",
		summary: "List providers",
		at:      atNone,
		doc:     "The person's custom OpenAI-compatible providers, each an access kind an agent can name like xai: its name, label, API base (above /v1) and the models it last offered or the person listed. Never a key: a key is the secret model/<name>, optional, set with PUT /api/v0/secrets/model/{name}. A provider is added or changed with PUT and removed with DELETE, and its list is read again on the next request. " + noReadDoc + "A turn token may read the list too: names, labels, URLs and models, never a key.",
		replies: []reply{ok(200, ProviderList{}, "The providers."), fail(404, "This service keeps no providers: a runner's settings are the server's."), storeFailed},
		serve:   plain((*API).listProviders)},
	{method: "PUT", path: "/api/v0/providers/{name}", op: "setProvider", level: policy.Permissions, in: inNone,
		tag:     "Settings",
		summary: "Add or change a provider",
		at:      atNone,
		doc: "Keep one custom provider, adding it when its name is new and replacing it when it is not. The name is the access kind an agent names: small letters, digits, - and _, 1 to 64, and not a model key's name (openrouter, xai, anthropic, openai, gemini), which is reserved to that key. The body is the provider's label, its API base above /v1 (http or https with a host; calls go to <url>/v1/chat/completions and the list to <url>/v1/models) and optionally the person's own model ids, used when the provider's own list cannot be read, and optionally the key its calls get, kept as the secret model/<name>. A provider that has a key (sent here or already kept as model/<name>) must use https; http is only for a provider with no key. Sending a key, or changing the URL of a provider that has one, also needs the setSecret action. " + noReadDoc +
			"The change is recorded as a settings.changed event named providers with the name as its key, with who made it. An API key or a Direct agent's turn only.",
		body:    ProviderInput{},
		replies: []reply{ok(200, settings.Provider{}, "The provider as stored."), badRequest, fail(404, "This service keeps no providers: a runner's settings are the server's."), storeFailed},
		serve:   plain((*API).setProvider)},
	{method: "DELETE", path: "/api/v0/providers/{name}", op: "removeProvider", level: policy.Permissions, in: inNone,
		tag:     "Settings",
		summary: "Remove a provider",
		at:      atNone,
		doc:     "Forget one custom provider by its name. A name that is not there is 404 and changes nothing; a turn that named it is refused with the same wording rather than run against a missing model. The change is recorded as a settings.changed event named providers with the name as its key, with who made it. No body is read. An API key or a Direct agent's turn only.",
		replies: []reply{{status: 204, doc: "Removed.", empty: true}, badRequest, fail(404, "No such provider, or this service keeps no providers."), storeFailed},
		serve:   plain((*API).removeProvider)},
}

// GET /api/v0/providers
func (a *API) listProviders(w http.ResponseWriter, _ *http.Request) {
	eps, ok, err := a.providerList()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "the providers could not be read")
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "this service keeps no providers: a runner's settings are the server's")
		return
	}
	writeJSON(w, http.StatusOK, ProviderList{Providers: eps})
}

const badProvider = "the body must be one JSON object with label and url, and optionally models and secret"

// PUT /api/v0/providers/{name} keeps one provider, adding it when the name is
// new and replacing it when it is not. The name is the access kind an agent
// names; a model key's name (openrouter, xai, ...) is reserved and refused.
func (a *API) setProvider(w http.ResponseWriter, r *http.Request) {
	s, ok := a.providerStore(r)
	if !ok {
		writeError(w, http.StatusNotFound, "this service keeps no providers: a runner's settings are the server's")
		return
	}
	var in ProviderInput
	if !decodeObject(r, &in) {
		writeError(w, http.StatusBadRequest, badProvider)
		return
	}
	name := r.PathValue("name")
	e := settings.Provider{Name: name, Label: strings.TrimSpace(in.Label), URL: strings.TrimSpace(in.URL), Models: in.Models}
	// Check the provider and the secret before either is written, so a
	// refused field changes nothing. The name is the access kind an agent
	// names; a model key's name (openrouter, xai, ...) is reserved and
	// refused. The writes run under the caller's key live check (withLive),
	// so a key revoked just before the handler answers 401 and changes
	// nothing, as every write does.
	if err := settings.CheckProvider(e); err != nil {
		var invalid *settings.Invalid
		if errors.As(err, &invalid) {
			writeError(w, http.StatusBadRequest, invalid.Error())
		} else {
			writeError(w, http.StatusBadRequest, "the provider is not valid")
		}
		return
	}
	modelName, err := credentials.NameOf(credentials.ModelKind, name)
	if err != nil {
		writeError(w, http.StatusBadRequest, credentials.ErrBadName.Error())
		return
	}
	var (
		secretName = modelName
		secretVal  credentials.Value
		keepSecret bool
	)
	if in.Secret != "" {
		keepSecret = true
		if a.cfg.Secrets == nil {
			writeError(w, http.StatusBadRequest, "this service keeps no secrets")
			return
		}
		v, err := credentials.NewValue([]byte(in.Secret))
		in.Secret = ""
		if err != nil {
			writeError(w, http.StatusBadRequest, credentials.ErrBadValue.Error())
			return
		}
		if v.CarriesAgentBusToken() {
			writeError(w, http.StatusBadRequest, secretIsAgentBusToken)
			return
		}
		secretVal = v
	}
	// Serialise the state read, authority check, provider and secret write,
	// list update and ProvidersChanged publication with every other provider
	// change. The post-write list is built from the pre-mutation snapshot, so
	// a later read cannot fail after the row was saved.
	a.providerMu.Lock()
	defer a.providerMu.Unlock()
	eps, supported, err := a.providerList()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "the providers could not be read")
		return
	}
	if !supported {
		writeError(w, http.StatusNotFound, "this service keeps no providers: a runner's settings are the server's")
		return
	}
	old, existed := providerNamed(eps, name)
	hasSecret := keepSecret
	if !hasSecret && a.cfg.Secrets != nil {
		st, err := a.cfg.Secrets.Status(modelName)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "the provider's secret could not be read")
			return
		}
		hasSecret = st.Set || st.Unusable
	}
	if hasSecret && providerOnHTTP(e.URL) {
		writeError(w, http.StatusBadRequest, providerKeyNeedsHTTPS)
		return
	}
	// A key can only be supplied, or its destination changed, with the
	// authority to set secrets; relabelling or relisting a provider that
	// keeps its URL and key needs only setProvider.
	if keepSecret || (hasSecret && (!existed || old.URL != e.URL)) {
		if !callerOf(r).decide(a, w, "setSecret", "") {
			return
		}
	}
	var secretErr error
	saved := false
	err = a.withLive(r, func() error {
		if err := s.SetProvider(e); err != nil {
			return err
		}
		saved = true
		if keepSecret {
			// The key, when one is sent, is kept as the secret model/<name> so
			// the relay adds it to the provider's calls. Nothing of its value
			// is shown, logged or recorded.
			if _, err := a.cfg.Secrets.Set(secretName, secretVal, credentials.Write{By: actorOf(r), Expect: credentials.Expect{Any: true}}); err != nil {
				secretErr = err
				return err
			}
		}
		return nil
	})
	if saved {
		a.providerChanged(withProvider(eps, e), name)
	}
	if err != nil {
		if writeRevoked(w, err) {
			return
		}
		if secretErr != nil {
			switch {
			case errors.Is(secretErr, credentials.ErrBadValue):
				writeError(w, http.StatusBadRequest, credentials.ErrBadValue.Error())
			case errors.Is(secretErr, credentials.ErrNotUndone):
				writeError(w, http.StatusInternalServerError, credentials.ErrNotUndone.Error())
			case errors.Is(secretErr, credentials.ErrNotCleaned):
				writeError(w, http.StatusInternalServerError, credentials.ErrNotCleaned.Error())
			case errors.Is(secretErr, credentials.ErrNotCleanedKept):
				writeError(w, http.StatusInternalServerError, credentials.ErrNotCleanedKept.Error())
			default:
				writeError(w, http.StatusInternalServerError, "the provider was saved, but its secret could not be kept")
			}
			return
		}
		var invalid *settings.Invalid
		if errors.As(err, &invalid) {
			writeError(w, http.StatusBadRequest, invalid.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "the provider could not be saved")
		return
	}
	writeJSON(w, http.StatusOK, e)
}

// DELETE /api/v0/providers/{name} forgets one provider. A name that is not
// there is 404 and changes nothing; a turn on it is refused by its turn, with
// the same wording, rather than run against a missing model.
func (a *API) removeProvider(w http.ResponseWriter, r *http.Request) {
	s, ok := a.providerStore(r)
	if !ok {
		writeError(w, http.StatusNotFound, "this service keeps no providers: a runner's settings are the server's")
		return
	}
	name := r.PathValue("name")
	// Serialise the state read, provider and secret removal, list update and
	// ProvidersChanged publication with every other provider change.
	a.providerMu.Lock()
	defer a.providerMu.Unlock()
	eps, supported, err := a.providerList()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "the providers could not be read")
		return
	}
	if !supported {
		writeError(w, http.StatusNotFound, "this service keeps no providers: a runner's settings are the server's")
		return
	}
	if err := a.withLive(r, func() error { return s.RemoveProvider(name) }); err != nil {
		if writeRevoked(w, err) {
			return
		}
		var invalid *settings.Invalid
		switch {
		case errors.As(err, &invalid):
			writeError(w, http.StatusBadRequest, invalid.Error())
		case errors.Is(err, settings.ErrProviderMissing):
			writeError(w, http.StatusNotFound, "no such provider: "+name)
		default:
			writeError(w, http.StatusInternalServerError, "the provider could not be removed")
		}
		return
	}
	// Forget the provider's key, if any: the name model/<name> was reserved
	// to this provider and is free again. A keyless provider has none, so no
	// remove is attempted; a failure to clean one up does not undo removing
	// the provider.
	if a.cfg.Secrets != nil {
		if n, err := credentials.NameOf(credentials.ModelKind, name); err == nil {
			if st, err := a.cfg.Secrets.Status(n); err == nil && (st.Set || st.Unusable) {
				if err := a.cfg.Secrets.Remove(n, credentials.Write{By: actorOf(r), Expect: credentials.Expect{Any: true}}); err != nil {
					if a.cfg.Logf != nil {
						a.cfg.Logf("provider.secret_remove_failed name=%s", name)
					}
				}
			}
		}
	}
	a.providerChanged(withoutProvider(eps, name), name)
	w.WriteHeader(http.StatusNoContent)
}
