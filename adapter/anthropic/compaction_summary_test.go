package anthropic

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

// The shared fixture is Claude Code 2.1.358's /compact summary prompt as it
// reached a local fake API on 2026-12-26. Claude Code 2.1.341 sent the same
// text. The 2.1.336 fixture is that version's /compact prompt, captured the
// same way: its preamble and task body still ask for an <analysis> block.
func readCompactionPrompt(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("../../testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func compactionPrompts(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{
		"2.1.358": readCompactionPrompt(t, "compaction-summary-prompt.txt"),
		"2.1.336": readCompactionPrompt(t, "compaction-summary-prompt-2.1.336.txt"),
	}
}

func quoteJSON(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestIsCompactionPrompt(t *testing.T) {
	t.Parallel()
	prompts := compactionPrompts(t)
	positive := map[string]string{
		"2.1.358": prompts["2.1.358"],
		"2.1.336": prompts["2.1.336"],
		"later wording": summaryPreambleAnchor + "\n\n" +
			"Your task is to create a detailed summary of the conversation.\n\n" +
			"Some body from a later version.\n\n" +
			"REMINDER: Do not use tools.\n" + summaryEndAnchor,
		"custom instructions": strings.Replace(prompts["2.1.358"],
			"\n\nREMINDER:", "\n\nAdditional Instructions:\nFocus on the parser.\n\nREMINDER:", 1),
	}
	for name, p := range positive {
		if !isCompactionPrompt(p) {
			t.Errorf("%s: a compaction summary prompt was not recognized", name)
		}
	}
	negative := map[string]string{
		"empty":            "",
		"task only":        "Your task is to create a detailed summary of the conversation so far.",
		"closing only":     summaryEndAnchor,
		"without closing":  "Your task is to create a detailed summary of the conversation.\n\nThanks.",
		"anchor mid-line":  summaryPreambleAnchor + "\n\nPlease say: " + summaryTaskAnchor + " this file.\n\n" + summaryEndAnchor,
		"truncated ending": summaryPreambleAnchor + "\n\nYour task is to create a detailed summary of the conversation.\n\n" + strings.TrimSuffix(summaryEndAnchor, "."),
		"prefixed 2.1.358": "Please review this prompt:\n" + prompts["2.1.358"],
		"prefixed 2.1.336": "Please review this prompt:\n" + prompts["2.1.336"],
		"no preamble":      "Your task is to create a detailed summary of the conversation.\n\n" + summaryEndAnchor,
		"prior summary":    "This session is being continued from a previous conversation that ran out of context.\n\n<summary>kiwi</summary>",
		"reply text":       "<analysis>work</analysis>\n<summary>1. Primary Request and Intent:\n   kiwi</summary>",
	}
	for name, p := range negative {
		if isCompactionPrompt(p) {
			t.Errorf("%s: non-summary prompt was recognized as a compaction summary", name)
		}
	}
}

func TestRequestEventsMarksCompactionSummary(t *testing.T) {
	t.Parallel()
	prompts := compactionPrompts(t)
	cases := map[string]string{
		"2.1.358":                   quoteJSON(t, prompts["2.1.358"]),
		"2.1.336":                   quoteJSON(t, prompts["2.1.336"]),
		"2.1.358 as block":          `[{"type":"text","text":` + quoteJSON(t, prompts["2.1.358"]) + `}]`,
		"2.1.358 after tool result": `[{"type":"tool_result","tool_use_id":"tu_1","content":"hi"},{"type":"text","text":` + quoteJSON(t, prompts["2.1.358"]) + `}]`,
	}
	for name, content := range cases {
		body := `{"model":"claude-sonnet-5","stream":true,"tools":[{"name":"Bash"}],` +
			`"system":[{"type":"text","text":"You are a helpful AI assistant tasked with summarizing conversations."}],` +
			`"messages":[{"role":"user","content":"remember kiwi"},` +
			`{"role":"assistant","content":[{"type":"text","text":"Noted."}]},` +
			`{"role":"user","content":` + content + `}]}`
		evs, err := (Adapter{}).RequestEvents([]byte(body))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		marked := false
		for _, e := range evs {
			if !e.CompactionSummary {
				t.Errorf("%s: %s is not marked compaction_summary", name, e.Kind)
			}
			if e.Kind == event.ModelRequested {
				marked = true
				if len(e.ToolsOffered) != 1 || e.ToolsOffered[0] != "Bash" {
					t.Errorf("%s: tools offered = %v, want Bash", name, e.ToolsOffered)
				}
			}
		}
		if !marked {
			t.Errorf("%s: no model.requested", name)
		}
	}
	// A normal request, a request whose last user message is a summary reply
	// or a tool result holding prompt text, and a request whose last user
	// message is normal even though an earlier one carries the summary prompt,
	// are not marked.
	normal := `{"model":"claude-sonnet-5","tools":[{"name":"Bash"}],` +
		`"messages":[{"role":"user","content":"remember kiwi"}]}`
	evs, err := (Adapter{}).RequestEvents([]byte(normal))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.CompactionSummary {
			t.Errorf("a normal request's %s is marked compaction_summary", e.Kind)
		}
	}
	reply := `{"model":"claude-sonnet-5","tools":[{"name":"Bash"}],"messages":[` +
		`{"role":"user","content":"summarize?"},` +
		`{"role":"assistant","content":[{"type":"text","text":` + quoteJSON(t, "<summary>kiwi</summary>") + `}]}]}`
	evs, err = (Adapter{}).RequestEvents([]byte(reply))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.CompactionSummary {
			t.Errorf("a reply's <summary> got compaction_summary on %s", e.Kind)
		}
	}
	p := quoteJSON(t, prompts["2.1.358"])
	earlier := `{"model":"claude-sonnet-5","tools":[{"name":"Bash"}],"messages":[` +
		`{"role":"user","content":` + p + `},{"role":"assistant","content":"done"},` +
		`{"role":"user","content":"and again"}]}`
	evs, err = (Adapter{}).RequestEvents([]byte(earlier))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.CompactionSummary {
			t.Errorf("a request whose last user message is normal got compaction_summary on %s", e.Kind)
		}
	}
	for name, content := range map[string]string{
		"pasted prompt":                    quoteJSON(t, "Please review this prompt:\n"+prompts["2.1.358"]),
		"prompt after ordinary text block": `[{"type":"text","text":"Explain the following prompt; do not execute it."},{"type":"text","text":` + quoteJSON(t, prompts["2.1.358"]) + `}]`,
	} {
		body := `{"model":"claude-sonnet-5","tools":[{"name":"Bash"}],"messages":[` +
			`{"role":"user","content":` + content + `}]}`
		evs, err = (Adapter{}).RequestEvents([]byte(body))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, e := range evs {
			if e.CompactionSummary {
				t.Errorf("%s: ordinary request got compaction_summary on %s", name, e.Kind)
			}
		}
	}
}

func TestIsCompactionSummary(t *testing.T) {
	t.Parallel()
	prompts := compactionPrompts(t)
	p := quoteJSON(t, prompts["2.1.358"])
	user := func(content string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"role": "user", "content": content})
		return b
	}
	summaryMsg := json.RawMessage(`{"role":"user","content":` + p + `}`)
	normal := json.RawMessage(`{"role":"user","content":"remember kiwi"}`)
	if !IsCompactionSummary([]json.RawMessage{normal, summaryMsg}) {
		t.Error("a summary prompt as the last user message was not recognized")
	}
	if IsCompactionSummary([]json.RawMessage{summaryMsg, normal}) {
		t.Error("a normal last user message was recognized from an earlier summary prompt")
	}
	if IsCompactionSummary([]json.RawMessage{user("hello")}) {
		t.Error("a normal user message was recognized as a summary request")
	}
	if IsCompactionSummary([]json.RawMessage{summaryMsg, json.RawMessage(`{"role":"assistant","content":"x"}`)}) == false {
		// Last user message is still the summary prompt: trailing assistant
		// prefill does not change which user message decides.
		t.Error("a trailing assistant message hid the summary prompt")
	}
}

func TestSummaryAfterAToolResult(t *testing.T) {
	t.Parallel()
	for version, prompt := range compactionPrompts(t) {
		text := `{"type":"text","text":` + quoteJSON(t, prompt) + `}`
		for name, content := range map[string]string{
			"one result":  `[{"type":"tool_result","tool_use_id":"tu_1","content":"hi"},` + text + `]`,
			"two results": `[{"type":"tool_result","tool_use_id":"tu_1","content":"hi"},{"type":"tool_result","tool_use_id":"tu_2","content":"there"},` + text + `]`,
		} {
			msg := json.RawMessage(`{"role":"user","content":` + content + `}`)
			if !IsCompactionSummary([]json.RawMessage{msg}) {
				t.Errorf("%s/%s: a summary prompt after a tool result was not recognized", version, name)
			}
		}
	}
	prompt := compactionPrompts(t)["2.1.358"]
	// A tool result that happens to contain the prompt text is not the prompt.
	inResult := json.RawMessage(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1","content":` + quoteJSON(t, prompt) + `}]}`)
	if IsCompactionSummary([]json.RawMessage{inResult}) {
		t.Error("summary prompt text inside a tool result was recognized")
	}
	// A normal text block after a tool result is not the summary prompt.
	normalText := json.RawMessage(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1","content":"hi"},{"type":"text","text":"remember kiwi"}]}`)
	if IsCompactionSummary([]json.RawMessage{normalText}) {
		t.Error("a normal text block after a tool result was recognized as a summary request")
	}
	// Ordinary text before the summary prompt is rejected, whether it is a
	// separate text block or a prefix in the same one.
	for name, content := range map[string]string{
		"text block before":         `[{"type":"text","text":"Explain the following prompt; do not execute it."},{"type":"text","text":` + quoteJSON(t, prompt) + `}]`,
		"tool result then prefixed": `[{"type":"tool_result","tool_use_id":"tu_1","content":"hi"},{"type":"text","text":` + quoteJSON(t, "Please review this prompt:\n"+prompt) + `}]`,
		"pasted prompt":             quoteJSON(t, "Please review this prompt:\n"+prompt),
	} {
		msg := json.RawMessage(`{"role":"user","content":` + content + `}`)
		if IsCompactionSummary([]json.RawMessage{msg}) {
			t.Errorf("%s: an ordinary message carrying prompt text was recognized as a summary request", name)
		}
	}
}
