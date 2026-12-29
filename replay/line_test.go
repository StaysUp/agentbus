package replay

import (
	"testing"

	"github.com/staysup/agentbus/adapter"
	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/adapter/chatcompletions"
	"github.com/staysup/agentbus/adapter/openai"
)

// The gateway's line (adapter Line, its offLine rule for a side call) and own
// replay's main-thread identity (parts) tell the same requests apart in
// every format. Were they to differ, a call the record marks side could be
// read as the main thread's and carried into the next turn's history, or the
// agent's own call marked side. Codex review, 2026-12-17.
func TestLineAgreesWithMainIdentity(t *testing.T) {
	type side interface {
		split([]byte) (input, bool)
		parts(input, string) request
	}
	cases := []struct {
		name string
		a    adapter.Adapter
		f    side
		reqs []string
	}{
		{"claude", anthropic.Adapter{}, claude{}, []string{
			`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.341.d89;"},{"type":"text","text":"You are Claude Code.","cache_control":{"type":"ephemeral"}}],"messages":[],"tools":[{"name":"Bash"}]}`,
			`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.341.5b6;"},{"type":"text","text":"You are Claude Code."}],"messages":[],"tools":[{"name":"Bash"}]}`,
			`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.341.5b6;"},{"type":"text","text":"You are a Claude agent."}],"messages":[],"tools":[{"name":"Bash"}]}`,
			`{"system":"You are Claude Code.","messages":[],"tools":[{"name":"Bash"}]}`,
			`{"messages":[],"tools":[{"name":"Bash"}]}`,
		}},
		{"codex", openai.Adapter{}, codex{}, []string{
			`{"instructions":"You are Codex.","prompt_cache_key":"019b2c1e-0000-7000-8000-00000000main","input":[],"tools":[{"type":"function","name":"exec"}]}`,
			`{"instructions":"You are Codex, again.","prompt_cache_key":"019b2c1e-0000-7000-8000-00000000main","input":[],"tools":[{"type":"function","name":"exec"}]}`,
			`{"instructions":"You are Codex.","prompt_cache_key":"019b2c1e-0000-7000-8000-0000000other","input":[],"tools":[{"type":"function","name":"exec"}]}`,
			`{"instructions":"You are Codex.","input":[],"tools":[{"type":"function","name":"exec"}]}`,
		}},
		{"opencode", chatcompletions.Adapter{}, chatCompletions{}, []string{
			`{"messages":[{"role":"system","content":"You are opencode. /work"},{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"shell"}}]}`,
			`{"messages":[{"role":"system","content":"You are opencode. /work"},{"role":"user","content":"hi"},{"role":"assistant","content":"ok"}],"tools":[{"type":"function","function":{"name":"shell"}}]}`,
			`{"messages":[{"role":"system","content":"You are opencode. /tmp"},{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"shell"}}]}`,
			`{"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"shell"}}]}`,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lines := make([]string, len(tc.reqs))
			ids := make([]string, len(tc.reqs))
			for i, r := range tc.reqs {
				in, ok := tc.f.split([]byte(r))
				if !ok {
					t.Fatalf("replay cannot read request %d", i)
				}
				lines[i] = string(tc.a.Line([]byte(r)))
				ids[i] = tc.f.parts(in, "").id
			}
			for i := range tc.reqs {
				for j := i + 1; j < len(tc.reqs); j++ {
					if (lines[i] == lines[j]) != (ids[i] == ids[j]) {
						t.Errorf("requests %d and %d: same line %v, same main-thread identity %v", i, j, lines[i] == lines[j], ids[i] == ids[j])
					}
				}
			}
		})
	}
}
