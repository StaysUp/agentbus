package adapter_test

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/staysup/agentbus/adapter"
	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/adapter/chatcompletions"
	"github.com/staysup/agentbus/adapter/gemini"
	"github.com/staysup/agentbus/adapter/openai"
	"github.com/staysup/agentbus/event"
)

func TestStreamEvents(t *testing.T) {
	type ev struct{ name, data string }
	for _, c := range []struct {
		name, body string
		want       []ev
	}{
		{"LF", "event: a\ndata: 1\n\ndata: 2\n\n", []ev{{"a", "1"}, {"", "2"}}},
		{"CRLF", "event: a\r\ndata: 1\r\n\r\ndata: 2\r\n\r\n", []ev{{"a", "1"}, {"", "2"}}},
		{"CR", "event: a\rdata: 1\r\rdata: 2\r\r", []ev{{"a", "1"}, {"", "2"}}},
		{"no space after the colon", "event:a\ndata:1\n\n", []ev{{"a", "1"}}},
		{"only one space is dropped", "data:  1\n\n", []ev{{"", " 1"}}},
		{"data lines are joined", "data: {\ndata: }\n\n", []ev{{"", "{\n}"}}},
		{"an empty line inside the data", "data: 1\ndata\ndata: 2\n\n", []ev{{"", "1\n\n2"}}},
		{"comments and unknown fields", ": hi\n\nid: 1\nretry: 5\n: x\ndata: 1\n\n", []ev{{"", "1"}}},
		{"a byte order mark", "\ufeffdata: 1\n\n", []ev{{"", "1"}}},
		{"no data", "event: a\n\ndata: 1\n\n", []ev{{"", "1"}}},
		{"blank data", "data:\n\ndata: \n\ndata: 1\n\n", []ev{{"", "1"}}},
		{"a field that only starts like data", "database: 1\n\n", nil},
		{"cut before the blank line", "data: 1\n\nevent: b\ndata: 2", []ev{{"", "1"}, {"b", "2"}}},
		{"empty", "", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got []ev
			for e := range adapter.StreamEvents([]byte(c.body)) {
				got = append(got, ev{e.Name, string(e.Data)})
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("%q\n got %q\nwant %q", c.body, got, c.want)
			}
		})
	}
}

// Joined data lines are a copy: the gateway passes the same bytes on.
func TestStreamEventsLeavesTheBody(t *testing.T) {
	body := []byte("data: {\ndata: }\n\ndata: 1\ndata: 2\n\n")
	before := bytes.Clone(body)
	for e := range adapter.StreamEvents(body) {
		_ = append(e.Data, "xxxxxxxx"...)
	}
	if !bytes.Equal(body, before) {
		t.Errorf("the body changed to %q", body)
	}
}

// forms write one stream in other ways the format allows. A reply must read
// the same in each.
var forms = map[string]func(string) string{
	"CRLF":        func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") },
	"CR":          func(s string) string { return strings.ReplaceAll(s, "\n", "\r") },
	"no space":    func(s string) string { return strings.ReplaceAll("\n"+s, "\ndata: ", "\ndata:") },
	"comments":    func(s string) string { return ": hi\n\n" + strings.ReplaceAll(s, "\n\n", "\n\n: ping\n\n") },
	"ids":         func(s string) string { return "id: 1\nretry: 5\n" + s },
	"byte order":  func(s string) string { return "\ufeff" + s },
	"blank data":  func(s string) string { return "data:\n\n" + strings.ReplaceAll(s, "\n\n", "\n\ndata:\n\n") },
	"split JSON":  func(s string) string { return strings.ReplaceAll(s, "data: {", "data: {\ndata: ") },
	"extra blank": func(s string) string { return "\n\n" + strings.ReplaceAll(s, "\n\n", "\n\n\n") },
}

const anthropicTool = `event: message_start
data: {"type":"message_start","message":{"model":"claude-x","role":"assistant","usage":{"input_tokens":10,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"Bash","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"command\":\"ls\"}"}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":42}}

event: message_stop
data: {"type":"message_stop"}

`

const geminiText = `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"Hel"}]}}],"modelVersion":"gemini-x"}

data: {"candidates":[{"content":{"role":"model","parts":[{"text":"lo"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2},"modelVersion":"gemini-x"}

`

// A reply is recorded, and kept for own replay, the same in every form the
// stream format allows. A data line split in two, or an event with blank
// data, used to fail the call and lose its usage.
func TestRepliesReadTheSameInEveryForm(t *testing.T) {
	type builder interface {
		Build(status int, contentType string, data []byte) (json.RawMessage, string, error)
	}
	file := func(name string) string {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, c := range []struct {
		name string
		a    interface {
			ResponseEvents(status int, contentType string, body []byte) ([]event.Event, error)
		}
		body string
	}{
		{"anthropic", anthropic.Adapter{}, anthropicTool},
		{"openai", openai.Adapter{}, file("openai/testdata/tool_response_1.sse")},
		{"chatcompletions", chatcompletions.Adapter{}, file("chatcompletions/testdata/tool_response_1.sse")},
		{"gemini", gemini.Adapter{}, geminiText},
	} {
		want, err := c.a.ResponseEvents(200, "text/event-stream", []byte(c.body))
		if err != nil || len(want) == 0 || want[0].Error != "" || want[0].Usage == nil {
			t.Fatalf("%s: the plain form: %+v %v", c.name, want, err)
		}
		for form, write := range forms {
			t.Run(c.name+"/"+form, func(t *testing.T) {
				body := []byte(write(c.body))
				types := []string{"text/event-stream"}
				if c.name != "anthropic" {
					types = append(types, "") // these formats read a reply with no type too
				}
				for _, ct := range types {
					got, err := c.a.ResponseEvents(200, ct, body)
					if err != nil {
						t.Fatalf("recorded, type %q: %v", ct, err)
					}
					if !reflect.DeepEqual(got, want) {
						t.Errorf("recorded, type %q\n%+v\nwant\n%+v", ct, got, want)
					}
				}
				b, ok := c.a.(builder)
				if !ok {
					return // Gemini has no own replay
				}
				wantKept, wantStop, err := b.Build(200, "text/event-stream", []byte(c.body))
				if err != nil {
					t.Fatal(err)
				}
				kept, stop, err := b.Build(200, "text/event-stream", body)
				if err != nil {
					t.Fatalf("kept: %v", err)
				}
				if stop != wantStop || !sameJSON(t, kept, wantKept) {
					t.Errorf("kept %s %s\nwant %s %s", stop, kept, wantStop, wantKept)
				}
			})
		}
	}
}

// sameJSON leaves spacing aside: a data line split in two puts a line feed in
// the JSON, and own replay keeps the bytes as they came.
func sameJSON(t *testing.T, a, b []byte) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal(a, &x); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &y); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(x, y)
}

func TestOpensStream(t *testing.T) {
	for body, want := range map[string]bool{
		"data: x\n\n": true, "event: a\n": true, "id: 1\n": true, "retry: 5\n": true, ": note\n": true,
		"id\ndata: x\n\n": true, "data\r\n": true, "retry\r": true, "event": true, "\ufeffdata: x\n\n": true, "\n\ndata: x\n\n": true,
		"": false, `{"data":1}`: false, "database\n": false, "identity: x\n": false, "<html>": false,
	} {
		if got := adapter.OpensStream([]byte(body)); got != want {
			t.Errorf("OpensStream(%q) = %v, want %v", body, got, want)
		}
	}
}

// What follows [DONE] is read by neither chat completions reader.
func TestChatCompletionsEndAtDone(t *testing.T) {
	const plain = `data: {"model":"m","choices":[{"index":0,"delta":{"content":"Hi"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"
	body := []byte(plain + `data: {"model":"m","choices":[{"index":0,"delta":{"content":"!"}}]}` + "\n\n")
	evs, err := chatcompletions.Adapter{}.ResponseEvents(200, "text/event-stream", body)
	if err != nil || len(evs) == 0 || evs[0].Text != "Hi" {
		t.Errorf("recorded %+v %v, want the text Hi", evs, err)
	}
	kept, _, err := chatcompletions.Adapter{}.Build(200, "text/event-stream", body)
	if err != nil || !strings.Contains(string(kept), `"Hi"`) {
		t.Errorf("kept %s %v, want the text Hi", kept, err)
	}
}

// Whatever the bytes, the three line ends read alike, an event never holds a
// CR, and its data is never blank (go test -fuzz FuzzStreamEvents to search
// further than the seeds).
func FuzzStreamEvents(f *testing.F) {
	f.Add("event: a\ndata: 1\n\ndata: {\ndata: }\n\n")
	f.Add("\ufeffdata:\n\n: x\ndata")
	f.Fuzz(func(t *testing.T, s string) {
		s = strings.ReplaceAll(s, "\r", "")
		read := func(s string) (out []string) {
			for e := range adapter.StreamEvents([]byte(s)) {
				if strings.ContainsRune(e.Name+string(e.Data), '\r') || len(bytes.TrimSpace(e.Data)) == 0 {
					t.Fatalf("%q gave %q %q", s, e.Name, e.Data)
				}
				out = append(out, e.Name, string(e.Data))
			}
			return out
		}
		var whole []byte
		for rest := []byte(s); len(rest) > 0; {
			var one []byte
			one, rest = adapter.CutStreamEvent(rest)
			if len(one) == 0 {
				t.Fatalf("%q: an empty cut", s)
			}
			whole = append(whole, one...)
		}
		if string(whole) != s {
			t.Fatalf("%q cut into events joins back as %q", s, whole)
		}
		want := read(s)
		for _, end := range []string{"\r", "\r\n"} {
			if got := read(strings.ReplaceAll(s, "\n", end)); !reflect.DeepEqual(got, want) {
				t.Fatalf("%q with %q line ends: %q, want %q", s, end, got, want)
			}
		}
	})
}
