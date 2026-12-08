package runner

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/staysup/agentbus/redact"
)

// Codex round 4, #2: what a runner sends control has every credential it
// handled hidden in every string value, whatever its key: a finish's result
// holds a command's output, which is no event field. Made up.
func TestCallHidesKnownInEveryValue(t *testing.T) {
	const key = "FAKErunnerWire0123456789abcdef"
	redact.Known.Remember(key)
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
	}))
	defer srv.Close()
	body := map[string]any{"result": map[string]any{"output": "printed " + key}, "kind": key, "turn": key}
	if _, err := callErr(t.Context(), srv.Client(), srv.URL, "tok", body, nil, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "FAKErunnerWire") || !strings.Contains(got, "printed [hidden]") {
		t.Fatalf("sent %s", got)
	}
}
