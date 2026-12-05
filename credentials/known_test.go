package credentials

import (
	"os"
	"testing"

	"github.com/staysup/agentbus/redact"
)

// Every value here is made up.

func isKnown(t *testing.T, what, v string) {
	t.Helper()
	if got := redact.Known.Hide("x " + v); got != "x "+redact.Marker {
		t.Errorf("%s is not a known value: %q", what, got)
	}
}

// Codex round 5, #4: a credential the store keeps is known as soon as it is
// read, even one this process never wrote (kept before a restart): a key read
// for a list of models.
func TestReadCredentialsAreKnown(t *testing.T) {
	s := &Subscriptions{Dir: t.TempDir()}
	p, err := s.KeyFile("openai")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"key":"sk-FAKEreadKey0123456789abcdef"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Key("openai"); err != nil {
		t.Fatal(err)
	}
	isKnown(t, "a key read", "sk-FAKEreadKey0123456789abcdef")
}

// Codex round 5, #4: a key the store writes is known when it is written.
func TestWrittenCredentialsAreKnown(t *testing.T) {
	s := &Subscriptions{Dir: t.TempDir()}
	if err := s.SetKey("openai", "sk-FAKEsetKey0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	isKnown(t, "a key set", "sk-FAKEsetKey0123456789abcdef")
}
