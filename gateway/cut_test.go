package gateway

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

func responded(t *testing.T, evs []event.Event) event.Event {
	t.Helper()
	for _, e := range evs {
		if e.Kind == event.ModelResponded {
			return e
		}
	}
	t.Fatalf("no model.responded in %+v", evs)
	return event.Event{}
}

// A complete body that fails to decode is still an error.
func TestCompleteBadGzipReplyIsAnError(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		w.Header().Set("Content-Encoding", "gzip")
		w.Write([]byte{0x1f, 0x8b, 8, 0, 0, 0, 0, 0, 0, 0xff, 'n', 'o', 't', ' ', 'f', 'l', 'a', 't', 'e'})
	}))
	defer upstream.Close()
	gw, mem := newOpenAIGateway(t, upstream.URL)
	resp, err := rawClient().Post(gw.URL+"/backend-api/codex/responses", "application/json", strings.NewReader(codexRequest))
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(resp.Body)
	resp.Body.Close()
	evs := waitFor(t, mem, 2)
	if r := responded(t, evs); !strings.Contains(r.Error, "could not be decoded") {
		t.Fatalf("model.responded = %+v; want a decode error", r)
	}
}

// A vendor's connection that drops inside a stream line is recorded as one
// that drops between two events: the counts and the text the agent saw, the
// output count a lower bound, the cut named, and no tool call or turn end.
func TestAnthropicCutKeepsUsageAndText(t *testing.T) {
	const text = `data: {"type":"message_start","message":{"model":"claude-x","usage":{"input_tokens":1200,"output_tokens":1}}}` + "\n\n" +
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}` + "\n\n"
	const called = text + `data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tu_1","name":"ls","input":{}}}` + "\n\n" +
		`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}` + "\n\n"
	for _, c := range []struct {
		name, stream string
		output       int
		incomplete   bool
	}{
		{"between events", text, 1, true},
		{"inside a delta", text + `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_del`, 1, true},
		{"before message_stop", called, 9, false},
		{"inside message_stop", called + `data: {"type":"message_st`, 9, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Content-Length", fmt.Sprint(len(c.stream)+100))
				io.WriteString(w, c.stream)
			}))
			defer upstream.Close()
			gw, mem, g := newGatewayOf(t, upstream.URL)
			resp, err := rawClient().Post(gw.URL+"/s/s1/t/t_1/v1/messages", "application/json", strings.NewReader(okRequest))
			if err == nil {
				io.ReadAll(resp.Body)
				resp.Body.Close()
			}
			settled(t, g, "s1", "t_1")
			evs := mem.Events()
			for _, e := range evs {
				if e.Kind == event.ToolRequested || e.Kind == event.TurnCompleted {
					t.Errorf("a cut reply claims %s", e.Kind)
				}
			}
			r := responded(t, evs)
			if r.Error != "the stream ended before message_stop; the reply was cut off" || r.Text != "Hello" {
				t.Errorf("Error = %q, Text = %q", r.Error, r.Text)
			}
			if u := r.Usage; u == nil || u.InputTokens != 1200 || u.OutputTokens != c.output || u.OutputIncomplete != c.incomplete {
				t.Errorf("Usage = %+v; want 1200 in, %d out, incomplete %v", u, c.output, c.incomplete)
			}
		})
	}
}
