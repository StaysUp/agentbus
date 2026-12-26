package main

// The person's custom OpenAI-compatible providers as the service serves them:
// one harness provider per provider (what an agent names and a model list
// reads), one relay upstream per provider on control (what a runner's call is
// relayed to, with its key), and one /p/<name> gateway per provider on a
// runner (what the child's calls arrive on, to control's relay).

import (
	"net/http"
	"sync"

	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/settings"
)

// providerProviders is eps as harness providers: one per provider, its base
// URL and its key name (the secret model/<name>, optional; Key is the name,
// as harness.Providers' is). Control uses them to answer for a provider (an
// agent may name it, a model list reads its models) and a runner injects them
// before a turn on it.
func providerProviders(eps []settings.Provider) []harness.Provider {
	out := make([]harness.Provider, 0, len(eps))
	for _, e := range eps {
		out = append(out, harness.Provider{Name: e.Name, Label: e.Label, URL: e.URL, Key: e.Name, KeyLabel: e.Label, Models: e.Models})
	}
	return out
}

// providerKeyNames is the names of eps' keys, model/<name>, which
// credentials.ModelKey must accept for the relay to send a provider's key.
// A provider's key is optional: the relay sends none when it is not set.
func providerKeyNames(eps []settings.Provider) []string {
	out := make([]string, 0, len(eps))
	for _, e := range eps {
		out = append(out, e.Name)
	}
	return out
}

// providerGateways is the /p/<name> gateways a runner serves for its
// providers, by prefix, guarded: the runner learns a provider at a turn's
// start while the child's calls may be in flight, and it serves one until the
// provider is gone (a turn that started on it keeps working). The same
// gateways are what a turn's end settles, so their writes are recorded before
// the turn is reported done.
type providerGateways struct {
	mu sync.RWMutex
	m  map[string]*gateway.Gateway
}

func newProviderGateways() *providerGateways {
	return &providerGateways{m: map[string]*gateway.Gateway{}}
}

// get is the gateway whose prefix is path's, or nil: the one a call on path
// is routed to. Prefixes are whole segments, so /p/foo is not under /p/foobar.
func (e *providerGateways) get(path string) http.Handler {
	e.mu.RLock()
	defer e.mu.RUnlock()
	for pref, g := range e.m {
		if under(path, pref) {
			return g
		}
	}
	return nil
}

// add keeps g under prefix, returning true when it was installed and false
// when a gateway already stood there: the caller reuses the existing one and
// closes g, so a gateway serving calls is never replaced.
func (e *providerGateways) add(pref string, g *gateway.Gateway) (bool, *gateway.Gateway) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if existing, ok := e.m[pref]; ok {
		return false, existing
	}
	e.m[pref] = g
	return true, nil
}

// all is every gateway, for a turn's end (settle): the writes of a call on a
// provider are confirmed before the turn is reported done, as a static
// provider's are.
func (e *providerGateways) all() []*gateway.Gateway {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]*gateway.Gateway, 0, len(e.m))
	for _, g := range e.m {
		out = append(out, g)
	}
	return out
}
