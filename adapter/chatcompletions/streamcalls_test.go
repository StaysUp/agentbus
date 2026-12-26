package chatcompletions

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

// toolStream is a streamed reply with one chunk for each deltas: the
// tool_calls array the chunk carries.
func toolStream(deltas ...string) []byte {
	var b strings.Builder
	for _, d := range deltas {
		b.WriteString(`data: {"model":"m","choices":[{"index":0,"delta":{"tool_calls":[` + d + `]},"finish_reason":null}]}` + "\n\n")
	}
	b.WriteString(`data: {"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}` + "\n\ndata: [DONE]\n\n")
	return []byte(b.String())
}

// Every way a stream says which call a delta belongs to, read by both
// readers: the events and the reply kept for replay. The streams are made by
// hand, in the shapes the comments name.
func TestStreamedCallsStayApart(t *testing.T) {
	const (
		paris  = `"function":{"name":"weather","arguments":"{\"city\":\"Paris\"}"}`
		london = `"function":{"name":"weather","arguments":"{\"city\":\"London\"}"}`
		rome   = `"function":{"name":"weather","arguments":"{\"city\":\"Rome\"}"}`
	)
	both := [][3]string{{"a", "weather", `{"city":"Paris"}`}, {"b", "weather", `{"city":"London"}`}}
	three := append(both[:2:2], [3]string{"c", "weather", `{"city":"Rome"}`})
	for name, tc := range map[string]struct {
		stream []byte
		want   [][3]string // id, name, arguments
	}{
		// As OpenAI sends them: the id and name once, then the arguments.
		"an index for each call": {toolStream(
			`{"index":0,"id":"a","type":"function","function":{"name":"weather","arguments":""}}`,
			`{"index":1,"id":"b","type":"function","function":{"name":"weather","arguments":""}}`,
			`{"index":0,"function":{"arguments":"{\"city\":"}}`,
			`{"index":1,"function":{"arguments":"{\"city\":\"London\"}"}}`,
			`{"index":0,"function":{"arguments":"\"Paris\"}"}}`,
		), both},
		"the second call first": {toolStream(
			`{"index":1,"id":"b","type":"function",`+london+`}`,
			`{"index":0,"id":"a","type":"function",`+paris+`}`,
		), both},
		"the id and name on every delta": {toolStream(
			`{"index":0,"id":"a","type":"function","function":{"name":"weather","arguments":"{\"city\":"}}`,
			`{"index":0,"id":"a","type":"function","function":{"name":"weather","arguments":"\"Paris\"}"}}`,
			`{"index":1,"id":"b","type":"function",`+london+`}`,
		), both},
		// The index holds, whatever the ids say.
		"an index for each call, one id for both": {toolStream(
			`{"index":0,"type":"function",`+paris+`}`,
			`{"index":1,"type":"function",`+london+`}`,
			`{"index":0,"id":"a"}`,
			`{"index":1,"id":"a"}`,
		), [][3]string{{"a", "weather", `{"city":"Paris"}`}, {"a", "weather", `{"city":"London"}`}}},
		// Ollama: every call at index 0, each with its own id.
		"one index for two calls": {toolStream(
			`{"index":0,"id":"a","type":"function",`+paris+`}`,
			`{"index":0,"id":"b","type":"function",`+london+`}`,
		), both},
		"one index for two calls, the second in pieces": {toolStream(
			`{"index":0,"id":"a","type":"function",`+paris+`}`,
			`{"index":0,"id":"b","type":"function","function":{"name":"weather","arguments":"{\"city\":"}}`,
			`{"index":0,"function":{"arguments":"\"London\"}"}}`,
		), both},
		// Index 1 comes after the call b that took the place after index 0.
		"one index for two calls, then a new index": {toolStream(
			`{"index":0,"id":"a","type":"function",`+paris+`}`,
			`{"index":0,"id":"b","type":"function",`+london+`}`,
			`{"index":1,"id":"c","type":"function"}`,
			`{"index":1,`+rome+`}`,
		), three},
		"one index for two calls, then a new index with a late id": {toolStream(
			`{"index":0,"id":"a","type":"function",`+paris+`}`,
			`{"index":0,"id":"b","type":"function",`+london+`}`,
			`{"index":1,"type":"function",`+rome+`}`,
			`{"index":1,"id":"c"}`,
		), three},
		"one index for two calls, then a new index with an id used before": {toolStream(
			`{"index":0,"id":"a","type":"function",`+paris+`}`,
			`{"index":0,"id":"b","type":"function",`+london+`}`,
			`{"index":1,"id":"b","type":"function",`+rome+`}`,
		), append(both[:2:2], [3]string{"b", "weather", `{"city":"Rome"}`})},
		"one index for two calls, then a call that gets its index later": {toolStream(
			`{"index":0,"id":"a","type":"function",`+paris+`}`,
			`{"index":0,"id":"b","type":"function",`+london+`}`,
			`{"id":"c","type":"function","function":{"name":"weather","arguments":"{\"city\":"}}`,
			`{"index":1,"id":"c","function":{"arguments":"\"Rome\"}"}}`,
		), three},
		// Gemini's OpenAI endpoint: no index.
		"no index": {toolStream(
			`{"id":"a","type":"function",`+paris+`}`,
			`{"id":"b","type":"function",`+london+`}`,
		), both},
		"no index, both in one chunk": {toolStream(
			`{"id":"a","type":"function",` + paris + `},{"id":"b","type":"function",` + london + `}`,
		), both},
		"no index, in pieces": {toolStream(
			`{"id":"a","type":"function","function":{"name":"weather","arguments":"{\"city\":"}}`,
			`{"function":{"arguments":"\"Paris\"}"}}`,
			`{"id":"b","type":"function","function":{"name":"weather","arguments":"{\"city\":"}}`,
			`{"id":"b","function":{"arguments":"\"London\"}"}}`,
		), both},
		"no index, the ids taking turns": {toolStream(
			`{"id":"a","type":"function","function":{"name":"weather","arguments":"{\"city\":"}}`,
			`{"id":"b","type":"function","function":{"name":"weather","arguments":"{\"city\":"}}`,
			`{"id":"a","function":{"arguments":"\"Paris\"}"}}`,
			`{"id":"b","function":{"arguments":"\"London\"}"}}`,
		), both},
		"no index, the name again with a late id": {toolStream(
			`{"type":"function","function":{"name":"weather","arguments":"{\"city\":"}}`,
			`{"id":"a","function":{"name":"weather","arguments":"\"Paris\"}"}}`,
			`{"type":"function","function":{"name":"weather","arguments":"{\"city\":"}}`,
			`{"id":"b","function":{"name":"weather","arguments":"\"London\"}"}}`,
		), both},
		"no index, an id on the second call only": {toolStream(
			`{"type":"function",`+paris+`}`,
			`{"id":"b","type":"function",`+london+`}`,
		), [][3]string{{"", "weather", `{"city":"Paris"}`}, both[1]}},
		"no index at first": {toolStream(
			`{"id":"a","type":"function","function":{"name":"weather","arguments":""}}`,
			`{"index":0,"function":{"arguments":"{\"city\":\"Paris\"}"}}`,
		), both[:1]},
		"no index at first, then a later one with the id": {toolStream(
			`{"id":"a","type":"function","function":{"name":"weather","arguments":"{\"city\":"}}`,
			`{"index":1,"id":"a","function":{"arguments":"\"Paris\"}"}}`,
		), both[:1]},
		"no index and no id": {toolStream(
			`{"type":"function",`+paris+`}`,
			`{"type":"function",`+london+`}`,
		), [][3]string{{"", "weather", `{"city":"Paris"}`}, {"", "weather", `{"city":"London"}`}}},
		// A new id with no name goes on with the call at its index.
		"another id on a later delta": {toolStream(
			`{"index":0,"id":"x","type":"function","function":{"name":"weather","arguments":"{\"city\":"}}`,
			`{"index":0,"id":"a","type":"function","function":{"arguments":"\"Paris\"}"}}`,
		), both[:1]},
	} {
		t.Run(name, func(t *testing.T) {
			evs := reply(t, 200, "text/event-stream", tc.stream)
			var got [][3]string
			for _, e := range evs[1:] {
				if e.Kind != event.ToolRequested || e.Error != "" {
					t.Errorf("event %s: %q", e.Kind, e.Error)
				}
				got = append(got, [3]string{e.ToolID, e.ToolName, string(e.ToolInput)})
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("events: %q, want %q", got, tc.want)
			}

			raw, _, err := Adapter{}.Build(200, "text/event-stream", tc.stream)
			if err != nil {
				t.Fatal(err)
			}
			var msg struct {
				ToolCalls []toolCall `json:"tool_calls"`
			}
			if err := json.Unmarshal(raw, &msg); err != nil {
				t.Fatal(err)
			}
			got = nil
			for _, c := range msg.ToolCalls {
				got = append(got, [3]string{c.ID, c.Function.Name, c.Function.Arguments})
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("kept reply: %q, want %q", got, tc.want)
			}
		})
	}
}
