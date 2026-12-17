package main

import (
	"slices"
	"testing"

	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/harness"
)

// Every provider with a key has one Settings keeps: credentials, which
// imports nothing of the module, lists the names by hand. A provider with no
// key (local, a local model endpoint) is no key of Settings and is skipped.
func TestProviderKeysInSettings(t *testing.T) {
	t.Parallel()
	for _, p := range harness.Providers {
		if p.Key == "" {
			continue
		}
		if !slices.Contains(credentials.KeyNames, p.Key) || p.KeyLabel == "" {
			t.Errorf("%s: key %q is not one Settings keeps, or has no label", p.Name, p.Key)
		}
	}
}
