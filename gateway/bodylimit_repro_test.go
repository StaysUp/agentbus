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
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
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
		ex.rejectReply(rejected)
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
