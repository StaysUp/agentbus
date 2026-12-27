package gateway

import (
	"bufio"
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/staysup/agentbus/adapter"
	"github.com/staysup/agentbus/adapter/anthropic"
)

// A replaced call is refused whichever line ends the stream format allows
// the reply uses, mixed ones too, and no event of the reply is lost: a frame
// cut at LF can hold several events when some lines end in a bare CR.
func TestGuardReadsEveryEventOfAFrame(t *testing.T) {
	events := []string{
		"event: ping\ndata: {\"type\":\"ping\"}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"tu_1\",\"name\":\"Bash\",\"input\":{}}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"command\\\":\\\"make\\\",\\\"run_in_background\\\":true}\"}}\n\n",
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
	// A byte order mark opens a stream only. On a later line it makes the
	// field unknown, so the client passes over the ping and sees the call.
	fake := strings.Replace(all, "event: content_block_start\n", "\ufeffdata: {\"type\":\"ping\"}\nevent: content_block_start\n", 1)
	for _, c := range []struct{ name, reply string }{
		{"LF", all},
		{"CRLF", strings.ReplaceAll(all, "\n", "\r\n")},
		{"CR", cr(all)},
		{"CR first, then LF", mixed(0)},
		{"LF first, then CR", mixed(1)},
		{"byte order mark first", "\ufeff" + all},
		{"byte order mark later", fake},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, mem, _ := guardGateway(t, anthropic.Adapter{}, "text/event-stream", c.reply)
			out := post(t, srv.URL+"/s/s1/t/t_1/v1/messages", runBody)
			if strings.Contains(out, `"name":"Bash"`) {
				t.Fatalf("the replaced call reached the agent as written: %q", out)
			}
			refusedEvents(t, mem, 1)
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

// Whatever the bytes, the guard, which reads a stream piece by piece, reads
// the same events as the adapters, which read it whole: a call that is
// recorded is a call that was decided. And its pieces are the whole stream.
func FuzzGuardReadsWhatIsRecorded(f *testing.F) {
	for _, s := range []string{"data: a\n\ndata: b\n\n", "data: a\r\rdata: b\n\n", "\ufeffdata: a\n\n",
		"data: a\n\n\ufeffdata: b\ndata: c\n\n", "data: a\r\r\ndata: b\r\n\r\n", "event: x\n\ndata\n\ndata: a"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		type ev struct{ name, data string }
		var want, got []ev
		for e := range adapter.StreamEvents(body) {
			want = append(want, ev{e.Name, string(e.Data)})
		}
		b := &guardBody{br: bufio.NewReaderSize(bytes.NewReader(body), 16)}
		b.passByteOrderMark()
		for {
			one, err := b.nextEvent()
			if data, name := frameData(one); len(bytes.TrimSpace(data)) > 0 {
				got = append(got, ev{name, string(data)})
			}
			b.out.Write(one)
			if err != nil {
				break
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: the guard read %q, the adapters read %q", body, got, want)
		}
		if !bytes.Equal(b.out.Bytes(), body) {
			t.Errorf("%q passed on as %q", body, b.out.Bytes())
		}
	})
}
