// REPRODUCTION ONLY — do not merge as a fix.
//
// Demonstrates that the gateway buffers request and reply bodies with no
// size bound: a body larger than maxDecoded (64 MiB, the bound decode()
// already applies to compressed replies) is read whole into memory and
// forwarded, and an SSE frame with no newline grows without limit in
// readFrame. The desired behavior asserted here is the fix: reject the
// oversized request before forwarding it upstream, and cut an endless
// frame instead of growing it. Both tests fail on current main.
package gateway

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/adapter/openai"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/testwait"
)

// repeatReader streams n copies of b without holding them, so the test
// itself does not allocate the oversized body three times over.
type repeatReader struct {
	b byte
	n int64
}

func (r *repeatReader) Read(p []byte) (int, error) {
	if r.n == 0 {
		return 0, io.EOF
	}
	m := int64(len(p))
	if m > r.n {
		m = r.n
	}
	for i := int64(0); i < m; i++ {
		p[i] = r.b
	}
	r.n -= m
	return int(m), nil
}

func TestGatewayRejectsOversizedRequestBody(t *testing.T) {
	var upstreamLen int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		upstreamLen = n
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"model":"claude-x","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer upstream.Close()
	gw, _ := newGateway(t, upstream.URL)

	body := &repeatReader{b: 'a', n: maxDecoded + 1}
	req, _ := http.NewRequest("POST", gw.URL+"/s/sess-1/v1/messages", body)
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)

	if resp.StatusCode != http.StatusRequestEntityTooLarge || upstreamLen != 0 {
		t.Errorf("oversized request body was accepted whole: gateway status %d, upstream received %d bytes; want 413 and nothing forwarded", resp.StatusCode, upstreamLen)
	}
}

// A guard size rejection reaches the recording path: finish does not let
// the recording copy's terminal event clear it into a successful reply the
// agent never received. Both rejection exits (unstreamed reply, cut frame)
// record the same way.
func TestFinishKeepsGuardSizeRejection(t *testing.T) {
	for _, rejected := range []error{errReplyTooLarge, errFrameTooLarge} {
		mem := &event.Memory{}
		u, _ := url.Parse("http://127.0.0.1:1")
		g := New(u, anthropic.Adapter{}, mem)
		ex := &exchange{id: "x1", session: "s1", turn: "t1"}
		ex.rejectReply(rejected, nil)
		header := http.Header{}
		header.Set("Content-Type", "text/event-stream")
		// The recording copy holds the whole reply including its terminal
		// event, cut as a client disconnect would leave it.
		raw := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":5,\"output_tokens\":1}}}\n\n" +
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n" +
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
		g.finish(ex, http.StatusOK, header, []byte(raw), true)
		g.Close() // drains the emit queue into mem
		var mr *event.Event
		for i, e := range mem.Events() {
			if e.Kind == event.ModelResponded {
				mr = &mem.Events()[i]
			}
			if e.Kind != event.ModelResponded && e.Kind != event.SchemaUnexpected {
				t.Errorf("%v: rejected reply recorded %v event %q; want none", rejected, e.Kind, e.Error)
			}
		}
		if mr == nil {
			t.Fatalf("%v: no model.responded recorded", rejected)
		}
		if mr.Error != rejected.Error() {
			t.Errorf("%v: model.responded error = %q; want the size rejection %q", rejected, mr.Error, rejected.Error())
		}
	}
}

// A tool call the guard already forwarded stays recorded when a later
// frame's size rejection cuts the reply; calls from the rejected frame on
// do not, and no turn end is claimed. The recording copy here holds both
// calls and a stop reason: only the forwarded one survives.
func TestFinishKeepsForwardedToolOnGuardRejection(t *testing.T) {
	mem := &event.Memory{}
	u, _ := url.Parse("http://127.0.0.1:1")
	g := New(u, anthropic.Adapter{}, mem)
	ex := &exchange{id: "x1", session: "s1", turn: "t1"}
	ex.rejectReply(errFrameTooLarge, []forwardedCall{{id: "toolu_1", name: "Bash", input: []byte(`{"command":"git log"}`)}})
	header := http.Header{}
	header.Set("Content-Type", "application/json")
	raw := `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[` +
		`{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"git log"}},` +
		`{"type":"tool_use","id":"toolu_2","name":"Bash","input":{"command":"git push"}}` +
		`],"stop_reason":"tool_use","usage":{"input_tokens":5,"output_tokens":1}}`
	g.finish(ex, http.StatusOK, header, []byte(raw), true)
	g.Close() // drains the emit queue into mem
	var tools []event.Event
	for _, e := range mem.Events() {
		switch e.Kind {
		case event.ToolRequested:
			tools = append(tools, e)
		case event.ModelResponded:
			if e.Error != errFrameTooLarge.Error() {
				t.Errorf("model.responded error = %q; want %q", e.Error, errFrameTooLarge.Error())
			}
		case event.TurnCompleted:
			t.Errorf("rejected reply recorded a turn completion")
		}
	}
	if len(tools) != 1 || tools[0].ToolID != "toolu_1" || string(tools[0].ToolInput) != `{"command":"git log"}` {
		t.Errorf("tool.requested = %+v; want only the forwarded toolu_1 with its input", tools)
	}
}

// End to end: an allowed call streams through the guard and is forwarded,
// then an endless frame is cut. The forwarded call stays in the record;
// the reply still ends as a size rejection, not a success.
func TestGuardKeepsForwardedToolAfterOversizedFrame(t *testing.T) {
	reply := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":5,\"output_tokens\":1}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"Bash\",\"input\":{}}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"command\\\":\\\"git -C repo log\\\"}\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"data: " + strings.Repeat("a", maxFrame) + "\n\n"
	srv, mem, _ := guardGateway(t, anthropic.Adapter{}, "text/event-stream", reply)
	resp, err := http.DefaultClient.Post(srv.URL+"/s/s1/t/t_1/v1/messages", "application/json", strings.NewReader(runBody))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(got), "toolu_1") {
		t.Fatalf("agent did not receive the forwarded tool call: %q", got)
	}
	var mr *event.Event
	var tools []event.Event
	testwait.Until(t, "model.responded and the forwarded tool call", func() bool {
		mr, tools = nil, nil
		for i, e := range mem.Events() {
			switch e.Kind {
			case event.ModelResponded:
				mr = &mem.Events()[i]
			case event.ToolRequested:
				tools = append(tools, e)
			}
		}
		return mr != nil && len(tools) >= 1
	})
	if mr.Error != errFrameTooLarge.Error() {
		t.Errorf("model.responded error = %q; want %q", mr.Error, errFrameTooLarge.Error())
	}
	if len(tools) != 1 || tools[0].ToolID != "toolu_1" {
		t.Errorf("tool.requested = %+v; want only the forwarded toolu_1", tools)
	}
}

func TestReadFrameCapsEndlessLine(t *testing.T) {
	br := bufio.NewReader(strings.NewReader(strings.Repeat("a", maxDecoded+(8<<20))))
	frame, err := readFrame(br)
	if len(frame) > maxDecoded || err != errFrameTooLarge {
		t.Errorf("readFrame grew an endless line to %d bytes (err %v); want it cut at maxFrame with errFrameTooLarge", len(frame), err)
	}
}

// A quota reply past the bound fails the quota read with a fixed error
// instead of being buffered whole before the bounded decoder runs.
func TestReadQuotaRefusesOversizedReply(t *testing.T) {
	g := &Gateway{}
	resp := &http.Response{
		Header: make(http.Header),
		Body:   io.NopCloser(&repeatReader{b: 'a', n: maxDecoded + 1}),
	}
	err := g.readQuota(&exchange{}, &harness.PlanQuota{Format: harness.QuotaBuckets}, resp)
	if err != errQuotaTooLarge {
		t.Errorf("readQuota oversized: err = %v; want %v", err, errQuotaTooLarge)
	}
}

// A guarded unstreamed reply past the bound is refused whole: none of it
// goes on partly guarded. Before the bound it reached the client entire.
func TestGuardRefusesOversizedUnstreamedReply(t *testing.T) {
	reply := `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"` +
		strings.Repeat("a", maxDecoded) +
		`"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":1}}`
	srv, _, _ := guardGateway(t, anthropic.Adapter{}, "application/json", reply)
	resp, err := http.DefaultClient.Post(srv.URL+"/s/s1/t/t_1/v1/messages", "application/json", strings.NewReader(runBody))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	if len(got) >= len(reply) {
		t.Errorf("oversized guarded reply reached the client whole: %d bytes; want it refused past the bound", len(got))
	}
}

// A held ask call keeps its encounter-order slot: a later allowed call
// decided (and queued) before the hold flushes must not overtake it in the
// forwarded list a size rejection would report.
func TestGuardForwardedCallsKeepEncounterOrder(t *testing.T) {
	stream := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"m\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"Bash\",\"input\":{}}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"command\\\":\\\"git push\\\"}\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_2\",\"name\":\"Bash\",\"input\":{}}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"command\\\":\\\"git log\\\"}\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":1}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":5}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	d := &fakeDecider{allow: true, decided: true}
	b, g, _ := heldGuard(t, context.Background(), stream, []string{"git push"}, d)
	raw, _ := io.ReadAll(b)
	b.Close()
	g.Close()
	if !strings.Contains(string(raw), "toolu_1") || !strings.Contains(string(raw), "toolu_2") {
		t.Fatalf("both calls did not pass through: %q", raw)
	}
	gb := b.(*guardBody)
	if len(gb.forwardedCalls) != 2 || gb.forwardedCalls[0].id != "toolu_1" || gb.forwardedCalls[1].id != "toolu_2" {
		t.Fatalf("forwarded order = %+v; want toolu_1 then toolu_2 (encounter order)", gb.forwardedCalls)
	}
}

// A client-execution call outside the guard's command subset
// (tool_search_call) is tracked like any forwarded call, so a later size
// rejection still records it.
func TestGuardTracksClientExecutionCall(t *testing.T) {
	stream := "event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"item\":{\"id\":\"item_1\",\"type\":\"tool_search_call\",\"call_id\":\"call_1\",\"name\":\"tool_search\",\"execution\":\"client\",\"arguments\":\"{\\\"query\\\":\\\"x\\\"}\"}}\n\n" +
		"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"item_1\",\"type\":\"tool_search_call\",\"call_id\":\"call_1\",\"name\":\"tool_search\",\"execution\":\"client\",\"arguments\":\"{\\\"query\\\":\\\"x\\\"}\"}}\n\n" +
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"status\":\"completed\",\"output\":[]}}\n\n"
	mem := &event.Memory{}
	g := New(&url.URL{}, openai.Adapter{}, mem)
	defer g.Close()
	b := g.guardReply(context.Background(), &exchange{id: "x1", session: "s1", turn: "t_1"}, Rules{}, nil,
		io.NopCloser(strings.NewReader(stream)), func() {})
	if _, err := io.ReadAll(b); err != nil {
		t.Fatal(err)
	}
	b.Close()
	gb := b.(*guardBody)
	if len(gb.forwardedCalls) != 1 || gb.forwardedCalls[0].id != "call_1" || gb.forwardedCalls[0].name != "tool_search" {
		t.Fatalf("forwarded = %+v; want the tracked tool_search call", gb.forwardedCalls)
	}
}

// A forwarded call recorded without a name (a codex local_shell_call) is
// recorded under that name, as the adapter records it.
func TestFinishNamesUnnamedForwardedCallLocalShell(t *testing.T) {
	mem := &event.Memory{}
	u, _ := url.Parse("http://127.0.0.1:1")
	g := New(u, anthropic.Adapter{}, mem)
	ex := &exchange{id: "x1", session: "s1", turn: "t1"}
	ex.rejectReply(errFrameTooLarge, []forwardedCall{{id: "c1", input: []byte(`{"command":"git log"}`)}})
	header := http.Header{}
	header.Set("Content-Type", "application/json")
	raw := `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[{"type":"tool_use","id":"c1","name":"Bash","input":{"command":"git log"}}],"stop_reason":"tool_use","usage":{"input_tokens":5,"output_tokens":1}}`
	g.finish(ex, http.StatusOK, header, []byte(raw), true)
	g.Close()
	for _, e := range mem.Events() {
		if e.Kind == event.ToolRequested && e.ToolName != "local_shell_call" {
			t.Errorf("synthesized tool.requested name = %q; want local_shell_call", e.ToolName)
		}
		if e.Kind == event.ToolRequested {
			return
		}
	}
	t.Fatal("no synthesized tool.requested recorded")
}
