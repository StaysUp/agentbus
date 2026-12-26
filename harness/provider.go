package harness

import "sync"

// A provider is a model API that speaks Chat Completions, reached by a
// harness that can be pointed at any such API (OpenCode). It is data:
// its name (the access kind an agent names), its base URL, the key set in
// Settings that control adds to its calls, and the models offered first. Its calls go through the service at ProviderPrefix(name) and on to
// URL + /v1/chat/completions, recorded by adapter/chatcompletions, as an
// OpenRouter agent's are. The child never holds the key: it gets a
// placeholder, and control's relay puts the key on the call.
//
// OpenCode Zen's free models (opencode/big-pickle) are not a provider: Zen
// answers every client but OpenCode's own "Free usage limit reached. Free
// models work in OpenCode", and through the gateway the unmodified opencode
// 2.1.1 got that 429 too, with its own headers passed on (checked
// 2026-11-24: same headers by curl, HTTP/1.1 and 2, refused; the same opencode
// straight to Zen answered). Reaching them would mean posing as OpenCode.
type Provider struct {
	// Name is the access kind an agent names, and the relay's name for it.
	Name string
	// Label is its name for the person.
	Label string
	// URL is its API base, above /v1.
	URL string
	// Key names the key set in Settings that its calls carry.
	Key string
	// KeyLabel is the key's name for the person, such as "xAI API key".
	KeyLabel string
	// Models are offered first; any model id is accepted.
	Models []string
}

// Providers are every provider an agent can name.
//
// xai: xAI's API, https://api.x.ai/v1/chat/completions with an xAI API key
// (OpenCode's own xai provider, packages/core/src/plugin/provider/xai.ts,
// opencode 54b4698, 2026-11-17). Its usage reports its own charge as
// cost_in_usd_ticks (adapter/chatcompletions). grok-4.7 is litellm's newest
// xai/ chat model (model_prices_and_context_window.json, 2026-11-24).
var Providers = []Provider{
	{Name: "xai", Label: "xAI key", URL: "https://api.x.ai", Key: "xai", KeyLabel: "xAI API key",
		Models: []string{"grok-4.7", "grok-4.6", "grok-4.5"}},
}

// extraMu and extraProviders are the custom providers control injected from
// its settings: a provider with a base URL and an optional key, sourced from
// settings instead of the static slice above. They are set by control (cmd,
// from its settings, and on a runner from its settings snapshot) and read by
// ProviderOf and providerAccess below; the static Providers are never
// replaced, so a harness's own list is unchanged.
var (
	extraMu        sync.RWMutex
	extraProviders []Provider
)

// SetExtraProviders makes each provider in extra one an agent can name, in
// place of the ones set before: the names control's providers have, which no
// reserved key name (xai and the rest) can take, so one name is one thing.
// Nil or empty clears them. Safe to call at once from many goroutines;
// ProviderOf reads it under a lock.
func SetExtraProviders(extra []Provider) {
	extraMu.Lock()
	extraProviders = append([]Provider(nil), extra...)
	extraMu.Unlock()
}

// extraProviderList is a copy of the injected providers.
func extraProviderList() []Provider {
	extraMu.RLock()
	defer extraMu.RUnlock()
	return append([]Provider(nil), extraProviders...)
}

// AllProviders are every provider an agent can name: the static ones and the
// injected ones (control's providers), in that order. Control builds its
// gateways and its relay upstreams from this, so a provider added or removed
// takes effect when it is re-read.
func AllProviders() []Provider {
	out := append([]Provider(nil), Providers...)
	return append(out, extraProviderList()...)
}

// ProviderOf is the provider an access kind names: the static ones, then the
// injected ones (a custom provider).
func ProviderOf(kind string) (Provider, bool) {
	for _, p := range AllProviders() {
		if p.Name == kind {
			return p, true
		}
	}
	return Provider{}, false
}

// ExtraProviderOf is the custom provider named kind, when control injected
// one: one of the providers SetExtraProviders added, not one of the static
// providers. It is what a model list reads the models of — the provider's
// own list, or the person's own list — and what a runner injects before a
// turn on it.
func ExtraProviderOf(kind string) (Provider, bool) {
	extraMu.RLock()
	defer extraMu.RUnlock()
	for _, p := range extraProviders {
		if p.Name == kind {
			return p, true
		}
	}
	return Provider{}, false
}

// ProviderPrefix is the path under a turn's base URL that the service
// forwards to the provider named name.
func ProviderPrefix(name string) string { return "/p/" + name }

// providerAccess is an Access for each provider: the static ones and the
// injected ones (control's custom providers), so a harness's access list, an
// agent's check and a model list all offer the injected ones beside the
// static providers.
func providerAccess() []Access {
	all := AllProviders()
	out := make([]Access, len(all))
	for i, p := range all {
		out[i] = Access{Kind: p.Name, Label: p.Label, Models: p.Models, AnyModel: true}
	}
	return out
}
