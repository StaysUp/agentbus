//go:build integration

package run

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/redact"
	"github.com/staysup/agentbus/store"
)

// An agent's own error longer than a turn's error line is kept whole in its
// error_tail, its secrets hidden: Claude Code's result with is_error, which
// it writes on its stdout, was cut to the error's 300 bytes and its rest kept
// nowhere (its stderr held nothing). Made up, in the shape claude 2.1 writes.
func TestAnAgentsLongErrorIsKeptWhole(t *testing.T) {
	const key = "FAKElongError0123456789"
	redact.Known.Remember(key)
	var reason strings.Builder
	reason.WriteString("API Error: 400 the request was refused.")
	for i := range 12 {
		reason.WriteString(" Part " + string(rune('a'+i)) + " of why it was refused, which the agent wrote in full.")
	}
	reason.WriteString(" It named " + key + " and ended here.")
	long := reason.String()
	script := `printf '%s\n' '{"type":"result","subtype":"success","is_error":true,"result":"` + long + `"}'; exit 1`
	e, st := signInEngine(t, script, "")
	got := endedTurn(t, e, st, Request{})
	if got.State != store.RunFailed || len(got.Error) > event.ErrorLineMax || !strings.HasPrefix(got.Error, "API Error: 400") {
		t.Fatalf("state %s, error %q", got.State, got.Error)
	}
	whole := strings.ReplaceAll(long, key, redact.Marker)
	if !strings.HasSuffix(got.ErrorTail, whole) || strings.Contains(got.ErrorTail, key) {
		t.Errorf("error tail\n%q\nwant it to end with\n%q", got.ErrorTail, whole)
	}
	if len(got.ErrorTail) > ErrorTailMax {
		t.Errorf("error tail of %d bytes, past its %d", len(got.ErrorTail), ErrorTailMax)
	}
}
