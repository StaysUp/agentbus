package adapter

import (
	"encoding/json"
	"testing"
)

// Canon reads two system prompts that differ only in key order, spacing and
// where the cache markers sit as one line, and two that differ in a word as
// two.
func TestCanon(t *testing.T) {
	a := Canon(json.RawMessage(`[{"type":"text","text":"You are Claude Code.","cache_control":{"type":"ephemeral","ttl":"1h"}},{"text":"# Environment","type":"text"}]`))
	b := Canon(json.RawMessage(`[ {"text":"You are Claude Code.","type":"text"}, {"type":"text","text":"# Environment","cache_control":{"type":"ephemeral"}} ]`))
	c := Canon(json.RawMessage(`[{"type":"text","text":"You are a Claude agent."},{"type":"text","text":"# Environment"}]`))
	if string(a) != string(b) {
		t.Errorf("one system prompt read as two lines:\n%s\n%s", a, b)
	}
	if string(a) == string(c) {
		t.Errorf("two system prompts read as one line: %s", a)
	}
	if got := Canon(nil, json.RawMessage(`null`)); got != nil {
		t.Errorf("Canon of nothing = %q, want nil", got)
	}
}
