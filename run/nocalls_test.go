package run

import (
	"io"
	"testing"

	"github.com/staysup/agentbus/harness"
)

// A run called no model only when its harness says so on every line that ends
// a turn: one line that counts a call, or no such line, says nothing.
func TestNoModelCalls(t *testing.T) {
	const none = `{"type":"result","num_turns":0,"duration_api_ms":0,"result":""}`
	const one = `{"type":"result","num_turns":1,"duration_api_ms":808,"result":"noted"}`
	for _, c := range []struct {
		name, harness, out string
		want               bool
	}{
		{"built-in command", "claude", none + "\n", true},
		{"no last newline", "claude", none, true},
		{"model called", "claude", one + "\n", false},
		{"called, then none", "claude", one + "\n" + none + "\n", false},
		{"none, then called", "claude", none + "\n" + one + "\n", false},
		{"no end", "claude", `{"type":"system"}` + "\n", false},
		{"no output", "claude", "", false},
		{"a harness that does not say", "codex", `{"type":"turn.completed"}` + "\n", false},
	} {
		h, _ := harness.Get(c.harness)
		s := &idScanner{harness: h}
		_, _ = io.WriteString(s, c.out)
		if got := s.NoModelCalls(); got != c.want {
			t.Errorf("%s: %t, want %t", c.name, got, c.want)
		}
	}
}
