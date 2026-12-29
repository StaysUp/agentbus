package api

import (
	"testing"

	"github.com/staysup/agentbus/redact"
)

// r3#6: a key control accepts is a known value from then on, before any call
// uses it. Made up.
func TestAcceptedKeyIsKnown(t *testing.T) {
	t.Parallel()
	const key = "sk-ant-api03-FAKEaccepted0123456789abcdef"
	e, _, _ := modelsEnv(t)
	setModelKey(t, e, "anthropic", key)
	if got := redact.Known.Hide("text " + key); got != "text "+redact.Marker {
		t.Fatalf("not known: %q", got)
	}
}
