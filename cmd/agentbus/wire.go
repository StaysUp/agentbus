package main

// How a run's child reaches the service: the session's base URL goes into the
// child's environment or arguments only, never the service's own.

import (
	"context"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/staysup/agentbus/harness"
	engine "github.com/staysup/agentbus/run"
)

// runWire defaults to wireAgent and is replaceable by test stand-ins. The
// child gets the service's environment with the base URL set; the token is
// never in it, since the service reads the token from its file.
var runWire = wireAgent

// wireAgent builds the service's engine.Wire from its environment and path
// lookup. probed is the version the runner's latest probe read of a harness's
// program, "" when it read none (runner.ProgramVersion). Nil checks no version.
func wireAgent(getenv func(string) string, environ func() []string, lookPath func(string) (string, error), probed func(string) string) engine.Wire {
	return func(agent, baseURL string, acc engine.Access) (engine.Launch, error) {
		h, ok := harness.Get(agent)
		if !ok {
			return engine.Launch{}, engine.ErrNotFound
		}
		// A harness runs only on the access it offers: agy has no
		// OpenRouter way, and its Wire would send it to its own sign-in.
		if !harness.Offers(h.Info(), acc.Kind) {
			kind := acc.Kind
			if kind == "" {
				kind = harness.Subscription
			}
			return engine.Launch{}, engine.Refused(http.StatusBadRequest, h.Info().Label+" cannot run on access "+kind)
		}
		var env, pre []string
		prov, isProvider := harness.ProviderOf(acc.Kind)
		switch {
		case acc.Kind == harness.None:
			// No model: nothing points the child anywhere.
		case isProvider:
			// A provider's key is only ever control's, set in Settings: the
			// child gets the placeholder in the variable its config reads,
			// and control's relay puts the provider's key on the call. With no placeholder there is no
			// relay to do that, and nothing of this machine's is read.
			if acc.Placeholder == "" {
				return engine.Launch{}, engine.Refused(http.StatusBadRequest, "an agent on "+prov.Name+" runs only where control adds its key; run it on agentbus up or a runner")
			}
			env, pre = h.WireOpenRouter(harness.OpenRouterWire{Base: baseURL + harness.ProviderPrefix(prov.Name),
				KeyEnv: providerKeyEnv, Key: acc.Placeholder, StandIn: true, Model: acc.Model, Provider: prov.Name, Label: prov.Label})
			env = append(env, providerKeyEnv+"="+acc.Placeholder)
		case acc.Placeholder != "" && (acc.Kind == "" || acc.Kind == harness.Subscription):
			// A plan turn carries no stand-in since 0.6.11: it uses its
			// tool's own login on this machine. A control that sent one is
			// older than this runner.
			return engine.Launch{}, engine.Refused(http.StatusBadRequest, "control sent a plan turn a stand-in; update agentbus on control to this runner's version")
		case acc.Placeholder != "" && acc.Kind == harness.OpenRouter:
			// The key's variable holds the placeholder; control's gateway
			// adds the key from its own environment. Nothing of this
			// machine's environment is read.
			if acc.KeyEnv == "" {
				return engine.Launch{}, engine.Refused(http.StatusBadRequest, "this agent names no variable for its OpenRouter key")
			}
			env, pre = h.WireOpenRouter(harness.OpenRouterWire{Base: baseURL + openRouterPrefix,
				KeyEnv: acc.KeyEnv, Key: acc.Placeholder, StandIn: true, Model: acc.Model})
			env = append(env, acc.KeyEnv+"="+acc.Placeholder)
		case acc.Kind == harness.API:
			// The vendor's API key is only ever control's, set in Settings:
			// the child gets the placeholder, and control's relay adds the
			// key. With no placeholder there is no key to give, and none of
			// this machine's is read.
			if acc.Placeholder == "" || h.Info().APIKey == nil {
				return engine.Launch{}, engine.Refused(http.StatusBadRequest, "an agent on an API key runs only where control adds its key; run it on agentbus up or a runner")
			}
			env, pre = h.WireAPI(harness.APIWire{Base: baseURL + apiKeyPrefix(agent), Placeholder: acc.Placeholder, Model: acc.Model})
		case acc.Kind == "" || acc.Kind == harness.Subscription:
			// The tool's own login on this machine: the child reads it
			// where the tool keeps it, and its calls go through this
			// runner's gateway to the vendor (design 5.1).
			env, pre = h.Wire(baseURL)
		case acc.Kind == harness.OpenRouter:
			if acc.KeyEnv == "" || getenv(acc.KeyEnv) == "" {
				return engine.Launch{}, engine.Refused(http.StatusBadRequest, "this agent reads its OpenRouter key from "+
					acc.KeyEnv+", which is not set where the turn runs; set it and restart agentbus")
			}
			env, pre = h.WireOpenRouter(harness.OpenRouterWire{Base: baseURL + openRouterPrefix,
				KeyEnv: acc.KeyEnv, Key: getenv(acc.KeyEnv), Model: acc.Model})
			// The wiring sets the key's variable itself, as with a
			// placeholder: opencode reads the key by that name ({env:NAME}),
			// and a turn in a home of its own keeps none of this machine's
			// variables but those the wiring set (run/env.go).
			env = append(env, acc.KeyEnv+"="+getenv(acc.KeyEnv))
		default:
			return engine.Launch{}, engine.Refused(http.StatusBadRequest, "access must be subscription, openrouter, api or a provider (xai)")
		}
		bin, err := "", error(nil)
		if p := h.Info().Program; p != "" {
			// A harness with its own program runs it, never a name on PATH.
			if fi, serr := os.Stat(p); serr != nil || !fi.Mode().IsRegular() {
				return engine.Launch{}, engine.ErrNotFound
			}
			bin = p
		} else if bin, err = lookPath(agent); err != nil {
			return engine.Launch{}, engine.ErrNotFound
		}
		// The service's own value of the harness's endpoint variable never
		// reaches the turn, so a value set where agentbus started (the Claude
		// desktop app and Cursor set ANTHROPIC_BASE_URL) redirects nothing
		// and refuses nothing (#208). A key turn carries control's stand-in,
		// which each harness's key wire sends in place of a key of this
		// machine's; a plan turn sends the tool's own login.
		parent := withoutEnv(environ(), h.Info().OwnEndpointEnv)
		// A program older than a turn runs on is refused with why, as a
		// missing one is: opencode 1.x takes no --standalone and ended the
		// turn with its own usage text (#347). The version is the one the
		// runner's probe last read, so a turn starts no program but its
		// agent. The program is asked itself only when the probe read no
		// version of it, or one that says too old: a reading is up to a
		// probe interval old, and a newer program installed since then
		// counts at once. That question is asked in the environment the
		// launch hands the turn, so the service's value of the endpoint
		// variable reaches the program here no more than there.
		if info := h.Info(); info.Oldest > 0 && probed != nil {
			v := probed(agent)
			if v == "" || harness.TooOld(info, v) {
				v = harness.ProgramVersion(context.Background(), func() []string { return parent }, bin)
			}
			if harness.TooOld(info, v) {
				return engine.Launch{}, engine.Refused(http.StatusBadRequest, oldProgram(agent, info, v))
			}
		}
		return engine.Launch{Path: bin, Env: parent, SetEnv: env, Args: pre}, nil
	}
}

// oldProgram is the fixed reply when agent's program is older than a turn
// runs on. version is the program's own answer, shaped by
// harness.VersionToken.
func oldProgram(agent string, info harness.Info, version string) string {
	return "agent " + agent + " cannot start: the " + agent + " on this machine is version " + version +
		", and a turn needs " + info.Product + ". Install " + info.InstallHint() + ", then try again."
}

// openRouterPrefix is the path under a turn's base URL that the service
// forwards to OpenRouter, https://openrouter.ai/api: /openrouter/v1/messages
// for Claude Code, /openrouter/v1/responses for codex,
// /openrouter/v1/chat/completions for opencode. The key travels in the
// agent's own Authorization header, as a sign-in does, and is never stored.
// No format is translated: OpenRouter takes Anthropic Messages, the Responses
// API and Chat Completions (research note 2026-11-08, harnesses on other
// models). Each harness says how its child is pointed there
// (harness.Harness.WireOpenRouter).
const openRouterPrefix = "/openrouter"

// providerKeyEnv holds a provider agent's placeholder in its child's
// environment, where the harness's config reads it (harness.OpenRouterWire).
const providerKeyEnv = "AGENTBUS_PROVIDER_KEY"

// childEnv is the parent's environment with each of set replacing any entry
// of the same name. The parent's own environment is not changed.
func childEnv(parent, set []string) []string {
	out := make([]string, 0, len(parent)+len(set))
	for _, kv := range parent {
		k, _, _ := strings.Cut(kv, "=")
		replaced := false
		for _, s := range set {
			if sk, _, _ := strings.Cut(s, "="); sk == k {
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, kv)
		}
	}
	return append(out, set...)
}

// withoutEnv is env without the entries named in names.
func withoutEnv(env []string, names ...string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); !slices.Contains(names, k) {
			out = append(out, kv)
		}
	}
	return out
}
