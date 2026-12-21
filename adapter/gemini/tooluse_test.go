package gemini

import (
	"testing"

	"github.com/staysup/agentbus/event"
)

// A reply that used a built-in tool (googleSearch, codeExecution) counts the
// tool's prompt in toolUsePromptTokenCount, outside promptTokenCount
// (totalTokenCount = prompt + tool-use prompt + thoughts + candidates). It is
// input the call paid for.
func TestToolUsePromptTokensAreInput(t *testing.T) {
	reply := `{"candidates":[{"content":{"role":"model","parts":[{"text":"found it"}]},"finishReason":"STOP"}],` +
		`"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":60,"toolUsePromptTokenCount":900,` +
		`"candidatesTokenCount":20,"thoughtsTokenCount":5,"totalTokenCount":1025},"modelVersion":"gemini-3.8-flash-n"}`
	evs, err := Adapter{}.ResponseEvents(200, "application/json", []byte(reply))
	if err != nil {
		t.Fatal(err)
	}
	u := evs[0].Usage
	if u == nil {
		t.Fatal("no usage")
	}
	if got := u.InputTokens + u.CacheReadTokens + u.OutputTokens; got != 1025 {
		t.Errorf("usage %+v adds up to %d, the reply's totalTokenCount is 1025", u, got)
	}
	if u.InputTokens != 940 {
		t.Errorf("input tokens = %d, want 940 (40 not cached + 900 tool-use prompt)", u.InputTokens)
	}
}

// A usage field the adapter does not know is reported, as the other adapters
// report theirs, never dropped without a word.
func TestUnknownUsageFieldIsReported(t *testing.T) {
	reply := `{"candidates":[{"content":{"role":"model","parts":[{"text":"hi"}]},"finishReason":"STOP"}],` +
		`"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":1,"newBilledTokenCount":7}}`
	evs, _ := Adapter{}.ResponseEvents(200, "application/json", []byte(reply))
	for _, e := range evs {
		if e.Kind == event.SchemaUnexpected {
			return
		}
	}
	t.Errorf("no schema.unexpected for usageMetadata.newBilledTokenCount: %+v", evs)
}
