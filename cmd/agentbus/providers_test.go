package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/harness"
)

// A credentialed provider's key can be set in Settings. Explicitly keyless
// providers must not add a fake or empty key to the secret registry.
func TestProviderKeysInSettings(t *testing.T) {
	t.Parallel()
	for _, p := range harness.Providers {
		if p.NoCredential {
			if p.Key != "" || p.KeyLabel != "" {
				t.Errorf("%s is keyless but declares key %q / label %q", p.Name, p.Key, p.KeyLabel)
			}
			continue
		}
		if p.Key == "" || !slices.Contains(credentials.KeyNames, p.Key) || p.KeyLabel == "" {
			t.Errorf("%s: key %q is not one Settings keeps, or has no label", p.Name, p.Key)
		}
	}
}

func TestConfigureProviderEndpoints(t *testing.T) {
	t.Parallel()
	ollama, ok := harness.ProviderOf("ollama")
	if !ok {
		t.Fatal("ollama provider is not registered")
	}
	for _, tc := range []struct {
		name string
		raw  string
		bad  bool
	}{
		{name: "https origin", raw: "https://ollama.internal:11434"},
		{name: "trailing slash", raw: "http://127.0.0.1:11434/"},
		{name: "userinfo", raw: "http://user:secret@ollama.internal", bad: true},
		{name: "path", raw: "http://ollama.internal/api", bad: true},
		{name: "query", raw: "http://ollama.internal?token=secret", bad: true},
		{name: "fragment", raw: "http://ollama.internal/#secret", bad: true},
		{name: "unsupported scheme", raw: "file:///tmp/ollama", bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := config{getenv: func(name string) string {
				if name == ollama.EndpointEnv {
					return tc.raw
				}
				return ""
			}}
			err := c.configureProviderEndpoints()
			if tc.bad {
				if err == nil || strings.Contains(err.Error(), "secret") {
					t.Fatalf("invalid endpoint error = %v; want a fixed error without endpoint contents", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			u := c.providerURL(ollama)
			if u.Scheme != strings.Split(tc.raw, ":")[0] || u.Host == "" {
				t.Fatalf("configured endpoint = %s, want origin %s", u, tc.raw)
			}
		})
	}
}
