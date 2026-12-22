package gemini

import (
	"strings"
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

// A usage field the adapter does not know is reported by its name, as the
// other adapters report theirs, never dropped without a word: two unknown
// fields are two reports, and a field only an earlier chunk sent is still
// reported.
func TestUnknownUsageFieldIsReported(t *testing.T) {
	stream := "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"h\"}]}}]," +
		"\"usageMetadata\":{\"promptTokenCount\":10,\"newBilledTokenCount\":7}}\r\n\r\n" +
		"data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"i\"}]},\"finishReason\":\"STOP\"}]," +
		"\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":1,\"otherCount\":2}}\r\n\r\n"
	evs, err := Adapter{}.ResponseEvents(200, "text/event-stream", []byte(stream))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range evs {
		if e.Kind == event.SchemaUnexpected {
			got = append(got, e.Unexpected.Where+" "+e.Unexpected.Field)
		}
	}
	want := []string{"usageMetadata new_billed_token_count", "usageMetadata other_count"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("schema.unexpected = %q, want %q", got, want)
	}
}

// A key put where a field name belongs is never reported as a name.
func TestSnakeNameKeepsKeysOut(t *testing.T) {
	for in, want := range map[string]string{
		"toolUsePromptTokenCount": "tool_use_prompt_token_count",
		"newCount":                "new_count",
		"count2":                  "count2",
		"AKIAIOSFODNN7EXAMPLE":    "AKIAIOSFODNN7EXAMPLE",
		"eyJhbGciOiJIUzI1NiJ9":    "eyJhbGciOiJIUzI1NiJ9",
		"sk-ant-api03-abc":        "sk-ant-api03-abc",
	} {
		if got := snakeName(in); got != want {
			t.Errorf("snakeName(%q) = %q, want %q", in, got, want)
		}
	}
}
