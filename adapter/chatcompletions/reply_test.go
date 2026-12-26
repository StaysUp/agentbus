package chatcompletions

import (
	"encoding/json"
	"strings"
	"testing"
)

// llama.cpp llama-server b12578 whole and streamed replies (2026-11-20):
// the assistant message OpenCode would send back on the next request.

func TestBuildReadsAJSONReply(t *testing.T) {
	msg, stop, err := Adapter{}.Build(200, "application/json", fixture(t, "whole_response.json"))
	if err != nil || stop != "stop" {
		t.Fatalf("Build: %v %q", err, stop)
	}
	if string(msg) != `{"role":"assistant","content":"Hello!"}` {
		t.Errorf("message %s", msg)
	}
}

func TestBuildReadsAJSONToolReply(t *testing.T) {
	data := fixture(t, "whole_tool_response.json")
	var whole struct {
		Choices []struct {
			Message      json.RawMessage `json:"message"`
			FinishReason string          `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(data, &whole); err != nil {
		t.Fatal(err)
	}
	msg, stop, err := Adapter{}.Build(200, "application/json", data)
	if err != nil || stop != "tool_calls" {
		t.Fatalf("Build: %v %q", err, stop)
	}
	if string(msg) != string(whole.Choices[0].Message) {
		t.Errorf("got %s\nwant %s", msg, whole.Choices[0].Message)
	}
}

func TestBuildRebuildsAStreamedReply(t *testing.T) {
	msg, stop, err := Adapter{}.Build(200, "text/event-stream", fixture(t, "plain_response.sse"))
	if err != nil || stop != "stop" {
		t.Fatalf("Build: %v %q", err, stop)
	}
	if string(msg) != `{"role":"assistant","content":"Hello!"}` {
		t.Errorf("message %s", msg)
	}
}

func TestBuildRebuildsAStreamedToolReply(t *testing.T) {
	msg, stop, err := Adapter{}.Build(200, "text/event-stream", fixture(t, "tool_response_1.sse"))
	if err != nil || stop != "tool_calls" {
		t.Fatalf("Build: %v %q", err, stop)
	}
	want := `{"role":"assistant","content":"","tool_calls":[{"id":"u59ffvZ1u1PLK1zFM9h3QTZyHzCmDiRx","type":"function","function":{"name":"read_file","arguments":"{\"path\": \"notes.txt\"}"}}]}`
	if string(msg) != want {
		t.Errorf("got %s\nwant %s", msg, want)
	}
}

func TestBuildRefusesWhatItCannotRebuild(t *testing.T) {
	plain := string(fixture(t, "plain_response.sse"))
	cut, _, _ := strings.Cut(plain, `"finish_reason":"stop"`)
	for name, body := range map[string][]byte{
		"truncated stream": []byte(cut),
		"stream error":     []byte("data: {\"error\":{\"message\":\"overloaded\"}}\n\n"),
	} {
		if msg, _, err := (Adapter{}).Build(200, "text/event-stream", body); err == nil {
			t.Errorf("%s: rebuilt %s, want an error", name, msg)
		}
	}
	if _, _, err := (Adapter{}).Build(429, "application/json", []byte(`{"error":{"message":"busy"}}`)); err == nil {
		t.Error("a 429 was rebuilt")
	}
}

// A 200 reply that reported an error is never kept as history, streamed or
// whole.
func TestBuildRefusesAReplyWithAnError(t *testing.T) {
	for _, c := range []struct {
		name, contentType, body string
	}{
		{"no choices", "application/json", `{"error":{"code":502,"message":"the provider is down"}}`},
		{"beside a choice", "application/json", `{"error":{"message":"the provider is down"},"choices":[{"index":0,` +
			`"message":{"role":"assistant","content":"Hel"},"finish_reason":"stop"}]}`},
		{"in the choice", "application/json", `{"choices":[{"index":0,"message":{"role":"assistant","content":"Hel"},` +
			`"finish_reason":"stop","error":{"message":"the provider stopped"}}]}`},
		{"finish_reason alone", "application/json", `{"choices":[{"index":0,` +
			`"message":{"role":"assistant","content":"Hel"},"finish_reason":"error"}]}`},
		{"streamed finish_reason", "text/event-stream", `data: {"choices":[{"index":0,"delta":{"content":"Hel"},` +
			`"finish_reason":"error"}]}` + "\n\n"},
		{"streamed in the choice", "text/event-stream", `data: {"choices":[{"index":0,"delta":{"content":"Hel"},` +
			`"finish_reason":"stop","error":{"message":"the provider stopped"}}]}` + "\n\n"},
	} {
		if msg, _, err := (Adapter{}).Build(200, c.contentType, []byte(c.body)); err == nil {
			t.Errorf("%s: kept %s, want an error", c.name, msg)
		}
	}
}
