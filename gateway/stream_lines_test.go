package gateway

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/adapter"
	"github.com/staysup/agentbus/event"
)

// A forbidden call is refused whichever line ends the stream format allows
// the reply uses, mixed ones too, and no event of the reply is lost: a frame
// cut at LF can hold several events when some lines end in a bare CR.
func TestGuardReadsEveryEventOfAFrame(t *testing.T) {
	events := []string{
		"event: ping\ndata: {\"type\":\"ping\"}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"tu_1\",\"name\":\"Bash\",\"input\":{}}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"command\\\":\\\"git push\\\"}\"}}\n\n",
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n",
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":2}}\n\n",
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
	}
	cr := func(s string) string { return strings.ReplaceAll(s, "\n", "\r") }
	mixed := func(from int) string { // every second event ends its lines in CR
		var b strings.Builder
		for i, e := range events {
			if i%2 == from {
				e = cr(e)
			}
			b.WriteString(e)
		}
		return b.String()
	}
	all := strings.Join(events, "")
	for _, c := range []struct{ name, reply string }{
		{"LF", all},
		{"CRLF", strings.ReplaceAll(all, "\n", "\r\n")},
		{"CR", cr(all)},
		{"CR first, then LF", mixed(0)},
		{"LF first, then CR", mixed(1)},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, evs := guardWith(t, c.reply, Rules{Forbid: []string{"git push"}, Unlisted: Allow})
			if n := count(evs, event.ToolRefused); n != 1 {
				t.Errorf("%d tool.refused events, want 1", n)
			}
			if strings.Contains(out, `"name":"Bash"`) {
				t.Errorf("the forbidden call reached the agent as written: %q", out)
			}
			var got []string
			for e := range adapter.StreamEvents([]byte(out)) {
				got = append(got, e.Name)
			}
			want := "ping content_block_start content_block_delta content_block_stop message_delta message_stop"
			if s := strings.Join(got, " "); s != want {
				t.Errorf("the agent got events %q, want %q", s, want)
			}
		})
	}
}
