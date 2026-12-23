package credentials

import (
	"net/http"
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
// read, even one this process never wrote (kept before a restart): a key
// used for a call.
func TestReadCredentialsAreKnown(t *testing.T) {
	f, _ := files(t)
	n := name(t, "model/openai")
	if err := os.MkdirAll(f.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.file(n), []byte(`{"value":"sk-FAKEreadKey0123456789abcdef","version":"0123456789abcdef"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	v := newVendor(t)
	r, _ := http.NewRequest("GET", v.url+"/v1/models", nil)
	var resp *http.Response
	if err := f.Use(n, Call{Req: r, Host: v.host, Via: v.via, Reply: &resp}); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	isKnown(t, "a key read", "sk-FAKEreadKey0123456789abcdef")
}

// Codex round 5, #4: a key the store writes is known when it is written.
func TestWrittenCredentialsAreKnown(t *testing.T) {
	f, _ := files(t)
	if _, err := f.Set(name(t, "model/openai"), value(t, "sk-FAKEsetKey0123456789abcdef"), anyVersion); err != nil {
		t.Fatal(err)
	}
	isKnown(t, "a key set", "sk-FAKEsetKey0123456789abcdef")
}
