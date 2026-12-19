package main

// AGENTBUS_LOCAL_MODEL_URL's shape: the tests below pin localEndpoint, which
// makes the configured base resolve the same for the relay's calls (their
// paths already carry /v1; the gateway joins the base's path onto them) and
// for the list (models.Local targets <host>/v1/models either way).

import (
	"net/url"
	"testing"
)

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
