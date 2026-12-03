package credentials

import (
	"os"
	"path/filepath"
	"testing"
	"time"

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
// for a list of models, a sign-in and its refresh token.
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
	exp := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if err := os.WriteFile(filepath.Join(s.Dir, "claude.json"), []byte(`{"token":"FAKEreadToken0123456789","refresh":"FAKEreadRefresh0123456789","connected_at":"`+exp+`","expires_at":"`+exp+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.read("claude"); err != nil {
		t.Fatal(err)
	}
	isKnown(t, "a sign-in read", "FAKEreadToken0123456789")
	isKnown(t, "a refresh token read", "FAKEreadRefresh0123456789")
}

// Codex round 5, #4: a credential the store writes -- a key set, a sign-in,
// and a renewal's new token and refresh token -- is known when it is written.
func TestWrittenCredentialsAreKnown(t *testing.T) {
	s := &Subscriptions{Dir: t.TempDir()}
	if err := s.SetKey("openai", "sk-FAKEsetKey0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	isKnown(t, "a key set", "sk-FAKEsetKey0123456789abcdef")
	if err := s.write("claude", kept{Token: "FAKErenewedToken0123456789", Refresh: "FAKErenewedRefresh0123456789"}); err != nil {
		t.Fatal(err)
	}
	isKnown(t, "a renewed token", "FAKErenewedToken0123456789")
	isKnown(t, "a renewed refresh token", "FAKErenewedRefresh0123456789")
}
