package anthropic

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/staysup/agentbus/event"
)

func summaryPrompt(template, custom string) string {
	p := noToolsPreamble + template
	if custom != "" {
		p += additionalInstructions + custom
	}
	return p + noToolsTrailer
}

// The shared fixture gateway and replay tests build their requests from is
// Claude Code's whole-conversation summary prompt as the classifier eats it.
func TestCompactionSummaryFixtureMatchesClassifier(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../../testdata/compaction-summary-prompt.txt")
	if err != nil {
		t.Fatal(err)
	}
	if got := summaryPrompt(baseCompactPrompt, ""); string(b) != got {
		t.Error("testdata/compaction-summary-prompt.txt does not match the base compaction summary prompt")
	}
}

func TestIsCompactionPrompt(t *testing.T) {
	t.Parallel()
	positive := map[string]string{
		"base":          summaryPrompt(baseCompactPrompt, ""),
		"partial":       summaryPrompt(partialCompactPrompt, ""),
		"partial up to": summaryPrompt(partialCompactUpToPrompt, ""),
		"custom":        summaryPrompt(baseCompactPrompt, "Focus on the parser.\nKeep the tests."),
	}
	for name, p := range positive {
		if !isCompactionPrompt(p) {
			t.Errorf("%s: a compaction summary prompt was not recognized", name)
		}
	}
	negative := map[string]string{
		"empty":             "",
		"preamble only":     noToolsPreamble,
		"missing preamble":  baseCompactPrompt + noToolsTrailer,
		"missing trailer":   noToolsPreamble + baseCompactPrompt,
		"truncated trailer": noToolsPreamble + baseCompactPrompt + noToolsTrailer[:len(noToolsTrailer)-1],
		"extra before":      "hi\n" + summaryPrompt(baseCompactPrompt, ""),
		"extra after":       summaryPrompt(baseCompactPrompt, "") + "\nthanks",
		"unknown template":  noToolsPreamble + "Summarize this conversation." + noToolsTrailer,
		"blank custom":      noToolsPreamble + baseCompactPrompt + additionalInstructions + " \n\t" + noToolsTrailer,
		"prior summary":     "This session is being continued from a previous conversation that ran out of context.\n\n<summary>kiwi</summary>",
	}
	for name, p := range negative {
		if isCompactionPrompt(p) {
			t.Errorf("%s: non-summary prompt was recognized as a compaction summary", name)
		}
	}
}

func TestRequestEventsMarksCompactionSummary(t *testing.T) {
	t.Parallel()
	for name, p := range map[string]string{
		"base":     summaryPrompt(baseCompactPrompt, ""),
		"partial":  summaryPrompt(partialCompactPrompt, ""),
		"custom":   summaryPrompt(partialCompactUpToPrompt, "Keep the public API."),
		"as block": "",
	} {
		var content string
		if name == "as block" {
			b, _ := json.Marshal([]map[string]string{{"type": "text", "text": summaryPrompt(baseCompactPrompt, "")}})
			content = string(b)
		} else {
			b, _ := json.Marshal(p)
			content = string(b)
		}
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
	// A normal request, and a request whose last user message is normal even
	// though an earlier one carries the summary prompt, are not marked.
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
	p, _ := json.Marshal(summaryPrompt(baseCompactPrompt, ""))
	earlier := `{"model":"claude-sonnet-5","tools":[{"name":"Bash"}],"messages":[` +
		`{"role":"user","content":` + string(p) + `},{"role":"assistant","content":"done"},` +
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
}

func TestIsCompactionSummary(t *testing.T) {
	t.Parallel()
	p, _ := json.Marshal(summaryPrompt(baseCompactPrompt, ""))
	user := func(content string) json.RawMessage {
		b, _ := json.Marshal(map[string]string{"role": "user", "content": content})
		return b
	}
	summaryMsg := json.RawMessage(`{"role":"user","content":` + string(p) + `}`)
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
