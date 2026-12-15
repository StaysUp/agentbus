package api

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/redact"
)

// r3#6: a key control accepts is a known value from then on, before any call
// uses it. Made up.
func TestAcceptedKeyIsKnown(t *testing.T) {
	t.Parallel()
	const key = "sk-ant-api03-FAKEaccepted0123456789abcdef"
	e, _, _ := modelsEnv(t)
	if resp, raw := do(t, e.req(t, "PUT", "/api/v0/subscriptions/anthropic/key", strings.NewReader(`{"key":"`+key+`"}`))); resp.StatusCode != 204 {
		t.Fatalf("set the key: %d %s", resp.StatusCode, raw)
	}
	if got := redact.Known.Hide("text " + key); got != "text "+redact.Marker {
		t.Fatalf("not known: %q", got)
	}
}
