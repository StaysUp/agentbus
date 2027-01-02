package anthropic

import (
	"reflect"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

// A client that stops reading after message_stop leaves a partial line in
// the copy. The reply is complete and its events stand.
func TestPartialLineAfterMessageStopIgnored(t *testing.T) {
	body := "event: message_start\n" + `data: {"type":"message_start","message":{"model":"claude-x","usage":{"input_tokens":5,"output_tokens":1}}}` + "\n\n" +
		"event: content_block_start\n" + `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"hi"}}` + "\n\n" +
		"event: message_delta\n" + `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}` + "\n\n" +
		"event: message_stop\n" + `data: {"type":"message_stop"}` + "\n\n" +
		`data: {"ty`
	evs, err := Adapter{}.ResponseEvents(200, "text/event-stream", []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	wantKinds(t, evs, event.ModelResponded, event.TurnCompleted)
	if evs[0].Error != "" || evs[0].Text != "hi" {
		t.Fatalf("model.responded = %+v", evs[0])
	}
}

// A stream cut inside a data line reads as one cut before that line, wherever
// the cut falls: the counts and the text received so far stay, the output
// count is marked as in that cut, and the reply is never a finished one.
func TestCutInsideADataLineReadsAsACutBeforeIt(t *testing.T) {
	read := func(s string) []event.Event {
		evs, err := Adapter{}.ResponseEvents(200, "text/event-stream", []byte(s))
		if err != nil {
			t.Fatalf("cut after %q: %v", s[max(0, len(s)-40):], err)
		}
		return evs
	}
	lines := strings.SplitAfter(toolStream, "\n")
	before, started := "", false
	for _, line := range lines {
		if started && strings.HasPrefix(line, "data:") {
			want := read(before)
			wantKinds(t, want, event.ModelResponded)
			if want[0].Error != "the stream ended before message_stop" || want[0].Usage == nil || want[0].Usage.InputTokens != 120 {
				t.Fatalf("cut before %q: model.responded = %+v", line, want[0])
			}
			// The last cut leaves off only the closing brace.
			for n := len("data:"); n < len(strings.TrimRight(line, "\n")); n++ {
				if got := read(before + line[:n]); !reflect.DeepEqual(got, want) {
					t.Fatalf("cut after %q: events = %+v; want %+v", line[:n], got, want)
				}
			}
		}
		started = started || strings.Contains(line, `"type":"message_start"`)
		before += line
	}
}

// Only the cut line itself is forgiven. A line that arrived whole, or that no
// later byte could make JSON, is still an error, and so is a cut line with no
// message_start before it: there is nothing to keep.
func TestOnlyACutLastLineIsForgiven(t *testing.T) {
	start := stream(`{"type":"message_start","message":{"model":"m","usage":{"input_tokens":1,"output_tokens":1}}}`)
	for name, body := range map[string]string{
		"incomplete line, then more":      start + "data: {\"type\":\"content_blo\n\n" + stream(`{"type":"message_stop"}`),
		"incomplete line, then a cut one": start + "data: {\"type\":\"content_blo\ndata: {\"ty",
		"incomplete last line, ended":     start + "data: {\"type\":\"content_blo\n",
		"incomplete last line, ended CR":  start + "data: {\"type\":\"content_blo\r",
		"incomplete line, CR, then more":  start + "data: {\"type\":\r ",
		"malformed last line, not ended":  start + `data: {"type":}`,
		"only a cut line":                 `data: {"type":"message_start","message":{"mod`,
	} {
		if evs, err := (Adapter{}).ResponseEvents(200, "text/event-stream", []byte(body)); err == nil {
			t.Errorf("%s: events = %+v, want an error", name, evs)
		}
	}
}
