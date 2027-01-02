package adapter_test

import (
	"encoding/json"
	"testing"

	"github.com/staysup/agentbus/adapter"
	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/adapter/chatcompletions"
	"github.com/staysup/agentbus/adapter/gemini"
	"github.com/staysup/agentbus/adapter/openai"
)

// Each format's Prompted finds the turn's prompt where its harness puts the
// person's words, on the first request and later in the tool loop, and not
// in a request of another program, in a system prompt, or in the model's
// own words.
func TestPrompted(t *testing.T) {
	const prompt = "measure it"
	cases := []struct {
		name string
		a    adapter.Adapter
		yes  []string
		no   []string
	}{
		{
			name: "anthropic", a: anthropic.Adapter{},
			yes: []string{
				// Claude Code: reminders as blocks of their own, then the words.
				`{"messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>\nskills\n</system-reminder>"},{"type":"text","text":"measure it"}]}]}`,
				`{"messages":[{"role":"user","content":"  measure it\n"}]}`,
				`{"messages":[{"role":"user","content":[{"type":"text","text":"measure it"}]},{"role":"assistant","content":[{"type":"tool_use","id":"t","name":"Bash","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t","content":"ok"}]}]}`,
			},
			no: []string{
				`{"system":"measure it","messages":[{"role":"user","content":"Reply with the single word OK."}]}`,
				`{"messages":[{"role":"assistant","content":"measure it"}]}`,
				`{"messages":[{"role":"user","content":"measure it twice"}]}`,
				`not json`,
			},
		},
		{
			name: "openai", a: openai.Adapter{},
			yes: []string{
				// codex: AGENTS.md and the environment as user messages first.
				`{"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"# AGENTS.md"}]},{"type":"message","role":"user","content":[{"type":"input_text","text":"measure it"}]}]}`,
				`{"input":[{"role":"user","content":"measure it"},{"type":"function_call","call_id":"c","name":"exec","arguments":"{}"},{"type":"function_call_output","call_id":"c","output":"ok"}]}`,
			},
			no: []string{
				`{"instructions":"measure it","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"Reply with the single word OK."}]}]}`,
				`{"input":[{"type":"message","role":"developer","content":[{"type":"input_text","text":"measure it"}]}]}`,
			},
		},
		{
			name: "chatcompletions", a: chatcompletions.Adapter{},
			yes: []string{
				`{"messages":[{"role":"system","content":"You are opencode."},{"role":"user","content":"measure it"}]}`,
				`{"messages":[{"role":"user","content":[{"type":"text","text":"measure it"}]},{"role":"assistant","content":null,"tool_calls":[{"id":"c","type":"function","function":{"name":"shell","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c","content":"ok"}]}`,
			},
			no: []string{
				`{"messages":[{"role":"system","content":"measure it"},{"role":"user","content":"Reply with the single word OK."}]}`,
			},
		},
		{
			name: "gemini", a: gemini.Adapter{},
			yes: []string{
				// agy 1.5.5: the words inside <USER_REQUEST>, metadata after.
				`{"model":"m","project":"p","request":{"contents":[{"role":"user","parts":[{"text":"<USER_REQUEST>\nmeasure it\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-11-11T04:57:50Z.\n</ADDITIONAL_METADATA>"}]}]}}`,
				`{"contents":[{"role":"user","parts":[{"text":"measure it"}]},{"role":"model","parts":[{"functionCall":{"name":"run_command","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"name":"run_command","response":{"output":"ok"}}}]}]}`,
			},
			no: []string{
				`{"request":{"systemInstruction":{"role":"user","parts":[{"text":"measure it"}]},"contents":[{"role":"user","parts":[{"text":"Reply with the single word OK."}]}]}}`,
				`{"contents":[{"role":"model","parts":[{"text":"measure it"}]}]}`,
			},
		},
	}
	for _, tc := range cases {
		for _, b := range tc.yes {
			if !tc.a.Prompted([]byte(b), prompt) {
				t.Errorf("%s: the prompt not found in %s", tc.name, b)
			}
			if tc.a.Prompted([]byte(b), "  ") {
				t.Errorf("%s: an empty prompt found in %s", tc.name, b)
			}
		}
		for _, b := range tc.no {
			if tc.a.Prompted([]byte(b), prompt) {
				t.Errorf("%s: the prompt found in %s", tc.name, b)
			}
		}
	}
}

// Claude Code sends a prompt that runs a command as a block that names the
// command, then the command's text (2.1.353, 2026-12-19, issue #574). Only
// the block of the prompt's own command and arguments is the prompt.
func TestPromptedByACommand(t *testing.T) {
	body := func(block string) []byte {
		b, _ := json.Marshal(map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{
			map[string]string{"type": "text", "text": "<system-reminder>\nskills\n</system-reminder>"},
			map[string]string{"type": "text", "text": block},
			map[string]string{"type": "text", "text": "Say hello to world.\n"}}}}})
		return b
	}
	const named = "<command-message>hello</command-message>\n<command-name>/hello</command-name>\n"
	const hello = named + "<command-args>world</command-args>\n"
	for _, tc := range []struct {
		prompt, block string
		want          bool
	}{
		{"/hello world", hello, true},
		{"/hello\n world ", hello, true},
		{"/hello\tworld", hello, true},
		{"/plug:phello world", "<command-message>plug:phello</command-message>\n<command-name>/plug:phello</command-name>\n<command-args>world</command-args>\n", true},
		{" /hello\n world ", hello, false},
		{"/hello", named, true},
		{"/hello ", named, true},
		{"/hello", hello, false},
		{"/hello mars", hello, false},
		{"/other world", hello, false},
		{"hello world", hello, false},
		{"/", "<command-message></command-message>\n<command-name>/</command-name>\n", false},
		{"/tmp/x has a bug", "/tmp/x has a bug", true},
	} {
		if got := (anthropic.Adapter{}).Prompted(body(tc.block), tc.prompt); got != tc.want {
			t.Errorf("prompt %q, block %q: %v, want %v", tc.prompt, tc.block, got, tc.want)
		}
	}
}
