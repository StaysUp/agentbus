package adapter_test

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/staysup/agentbus/adapter"
	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/adapter/chatcompletions"
	"github.com/staysup/agentbus/adapter/openai"
)

// anthropicStream is a short Messages API stream: one text block, then the
// end of the turn.
const anthropicStream = "event: message_start\n" +
	`data: {"type":"message_start","message":{"model":"claude-x","usage":{"input_tokens":10,"output_tokens":1}}}` + "\n\n" +
	"event: content_block_start\n" +
	`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
	"event: content_block_delta\n" +
	`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}` + "\n\n" +
	"event: content_block_stop\n" +
	`data: {"type":"content_block_stop","index":0}` + "\n\n" +
	"event: message_delta\n" +
	`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}` + "\n\n" +
	"event: message_stop\n" +
	`data: {"type":"message_stop"}` + "\n\n"

// builder is the part of a format that keeps a whole reply for a replay.
type builder interface {
	Build(status int, contentType string, data []byte) (json.RawMessage, string, error)
}

// A media type is case-insensitive (RFC 9110, section 8.3.1). The gateway
// reads a reply's type so (Call.Reads), and so does each format's Build, so a
// stream sent as Text/Event-Stream reaches the adapter and its reply is kept.
// Its events are read the same way: the same events as text/event-stream, not
// a JSON error that records the call as failed with no usage.
func TestStreamTypeInAnyCase(t *testing.T) {
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cases := []struct {
		name string
		a    adapter.Adapter
		body []byte
	}{
		{"anthropic", anthropic.Adapter{}, []byte(anthropicStream)},
		{"openai", openai.Adapter{}, read("openai/testdata/plain_response.sse")},
		{"chatcompletions", chatcompletions.Adapter{}, read("chatcompletions/testdata/plain_response.sse")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			want, err := c.a.ResponseEvents(200, "text/event-stream", c.body)
			if err != nil {
				t.Fatal(err)
			}
			b, ok := c.a.(builder)
			if !ok {
				t.Fatalf("%s has no Build", c.name)
			}
			wantReply, wantStop, err := b.Build(200, "text/event-stream", c.body)
			if err != nil {
				t.Fatal(err)
			}
			for _, ct := range []string{"Text/Event-Stream", "TEXT/EVENT-STREAM; charset=utf-8"} {
				if !(adapter.Call{Replies: adapter.JSONOrSSE}).Reads(ct) {
					t.Fatalf("the gateway does not read a reply of type %q", ct)
				}
				got, err := c.a.ResponseEvents(200, ct, c.body)
				if err != nil {
					t.Errorf("%q: %v", ct, err)
					continue
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%q gives %+v, want %+v as for text/event-stream", ct, got, want)
				}
				reply, stop, err := b.Build(200, ct, c.body)
				if err != nil {
					t.Errorf("%q: Build: %v", ct, err)
					continue
				}
				if !bytes.Equal(reply, wantReply) || stop != wantStop {
					t.Errorf("%q: Build gives %s, %q; want %s, %q as for text/event-stream", ct, reply, stop, wantReply, wantStop)
				}
			}
		})
	}
}
