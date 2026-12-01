package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/harness"
	engine "github.com/staysup/agentbus/run"
)

// wireFor builds the service's wire with one variable set in the service's
// environment and a lookPath that finds every agent.
func wireFor(env map[string]string) engine.Wire {
	return runWire(
		func(k string) string { return env[k] },
		func() []string { return nil },
		func(name string) (string, error) { return "/usr/bin/" + name, nil },
	)
}

// A harness whose OwnEndpointEnv points at a foreign endpoint is refused, and
// the refusal names the variable, never its value.
func TestWireRefusesForeignEndpoint(t *testing.T) {
	for _, h := range harness.All() {
		v := h.Info().OwnEndpointEnv
		if v == "" {
			continue
		}
		const value = "https://user:secret@proxy.example/redirect"
		_, err := wireFor(map[string]string{v: value})(h.Info().Name, "http://127.0.0.1:8787/s/x/t/y", engine.Access{})
		var r *engine.Refusal
		if !errors.As(err, &r) || r.Status != http.StatusBadRequest {
			t.Fatalf("%s with %s=%q: %v, want a 400 refusal", h.Info().Name, v, value, err)
		}
		if !strings.Contains(r.Msg, v) {
			t.Errorf("%s: refusal %q does not name %s", h.Info().Name, r.Msg, v)
		}
		if strings.Contains(r.Msg, "proxy.example") || strings.Contains(r.Msg, "secret") {
			t.Errorf("%s: refusal %q quotes the variable's value", h.Info().Name, r.Msg)
		}
	}
}

// A harness whose OwnEndpointEnv points at the vendor's own endpoint
// (OwnEndpointHosts) is not refused: AgentBus pins its gateway over the
// variable, and the value redirects nothing. The Claude desktop app sets
// ANTHROPIC_BASE_URL to Anthropic's own API, so a turn there must run.
func TestWireAllowsVendorsOwnEndpoint(t *testing.T) {
	seen := false
	for _, h := range harness.All() {
		v := h.Info().OwnEndpointEnv
		if v == "" || len(h.Info().OwnEndpointHosts) == 0 {
			continue
		}
		seen = true
		value := "https://" + h.Info().OwnEndpointHosts[0]
		_, err := wireFor(map[string]string{v: value})(h.Info().Name, "http://127.0.0.1:8787/s/x/t/y", engine.Access{})
		var r *engine.Refusal
		if errors.As(err, &r) {
			t.Errorf("%s with %s=%q: refused %q, want it to launch", h.Info().Name, v, value, r.Msg)
		} else if err != nil {
			t.Errorf("%s with %s=%q: %v, want it to launch", h.Info().Name, v, value, err)
		}
	}
	if !seen {
		t.Skip("no harness declares OwnEndpointHosts")
	}
}

// OwnEndpoint matches only a value whose host is the vendor's own, and never
// one with no host or at another host.
func TestOwnEndpointHostMatch(t *testing.T) {
	info := harness.Info{OwnEndpointHosts: []string{"api.anthropic.com"}}
	for _, c := range []struct {
		value string
		own   bool
	}{
		{"https://api.anthropic.com", true},
		{"https://api.anthropic.com/", true},
		{"  https://api.anthropic.com  ", true},
		{"https://api.anthropic.com.evil.example", false},
		{"https://proxy.example", false},
		{"not a url", false},
		{"", false},
	} {
		if got := harness.OwnEndpoint(info, c.value); got != c.own {
			t.Errorf("OwnEndpoint(%q) = %v, want %v", c.value, got, c.own)
		}
	}
	// With no declared hosts, nothing is the vendor's own.
	if harness.OwnEndpoint(harness.Info{}, "https://api.anthropic.com") {
		t.Error("OwnEndpoint with no OwnEndpointHosts should be false")
	}
}
