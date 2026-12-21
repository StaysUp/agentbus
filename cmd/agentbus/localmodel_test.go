package main

// AGENTBUS_LOCAL_MODEL_URL's shape: the tests below pin localModelURL, which
// says what address is taken, and localEndpoint, which
// makes the configured base resolve the same for the relay's calls (their
// paths already carry /v1; the gateway joins the base's path onto them) and
// for the list (models.Local targets <host>/v1/models either way).

import (
	"net/url"
	"testing"
)

// The address is refused when it could carry a credential, when a client
// would drop part of it, or when its /v1 is written with a percent-escape,
// which normalizing could not take off an escaped path without losing a
// prefix's own escapes.
func TestLocalModelURLRefuses(t *testing.T) {
	for _, raw := range []string{
		"127.0.0.1:11434/v1",
		"ftp://127.0.0.1/v1",
		"http:///v1",
		"http://user:pass@127.0.0.1:11434/v1",
		"http://127.0.0.1:11434/v1?",
		"http://127.0.0.1:11434/v1?key=k",
		"http://127.0.0.1:11434/v1#frag",
		"http://h/p%2Fx/%761",
		"http://h/p%2Fx/%761/",
		"http://h/v%31",
	} {
		if u, ok := localModelURL(raw); ok {
			t.Errorf("%s: read as %s, want it refused", raw, u)
		}
	}
	for raw, want := range map[string]string{
		"http://127.0.0.1:11434/v1":     "http://127.0.0.1:11434",
		"https://models.internal/v1/":   "https://models.internal",
		"http://host/proxy%2Ftenant/v1": "http://host/proxy%2Ftenant",
		"http://host/proxy%2Ftenant":    "http://host/proxy%2Ftenant",
	} {
		u, ok := localModelURL(raw)
		if !ok || u.String() != want {
			t.Errorf("%s: got %v %t, want %s", raw, u, ok, want)
		}
	}
}

func TestLocalEndpointNormalizes(t *testing.T) {
	for raw, want := range map[string]string{
		"http://127.0.0.1:11434/v1":  "http://127.0.0.1:11434",
		"http://127.0.0.1:11434/v1/": "http://127.0.0.1:11434",
		"http://127.0.0.1:11434":     "http://127.0.0.1:11434",
		"http://127.0.0.1:8080":      "http://127.0.0.1:8080",
		// A base under a proxy prefix loses its own /v1 too: the calls'
		// paths carry it and the join concatenates, so a base that kept
		// it would send every call to /proxy/v1/v1/...
		"http://host/proxy/v1":           "http://host/proxy",
		"http://host/proxy/v1/":          "http://host/proxy",
		"http://host/proxy":              "http://host/proxy",
		"http://host/proxy/v1/x":         "http://host/proxy/v1/x",
		"http://host/proxy/v1/v1":        "http://host/proxy/v1",
		"http://host/proxy%2Ftenant/v1":  "http://host/proxy%2Ftenant",
		"http://host/proxy%2Ftenant/v1/": "http://host/proxy%2Ftenant",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := localEndpoint(u).String(); got != want {
			t.Errorf("%s: got %s, want %s", raw, got, want)
		}
	}
}
