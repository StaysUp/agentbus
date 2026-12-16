package gateway

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/event"
)

// repeatReader streams n copies of b without holding them, so a test does not
// allocate an oversized body more than once.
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

// TestGatewayRejectsOversizedRequestBody: a body past the bound is refused
// before it is buffered whole or forwarded, so one huge call fails 413 while
// the gateway keeps serving (443).
func TestGatewayRejectsOversizedRequestBody(t *testing.T) {
	var upstreamLen int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		upstreamLen = n
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"model":"claude-x","stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer upstream.Close()
	gw, mem := newGateway(t, upstream.URL)

	body := &repeatReader{b: 'a', n: maxDecoded + 1}
	req, _ := http.NewRequest("POST", gw.URL+"/s/sess-1/t/turn-1/v1/messages", body)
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
	// The refusal is recorded under the turn, so control can tell it from a
	// call that never arrived.
	evs := waitFor(t, mem, 1)
	if len(evs) != 1 || evs[0].Kind != event.CallRefused || evs[0].Status != http.StatusRequestEntityTooLarge ||
		evs[0].Turn != "turn-1" || evs[0].Session != "sess-1" {
		t.Errorf("events %+v, want one call.refused with 413 under turn-1", evs)
	}
}

// TestRelayedOversizedRequestIsRecorded: a relayed call's 413 is recorded
// under the exchange id its runner gave it, the id the runner and control
// name that call by, so control's record of the refusal matches the runner's
// (443, relayed.go). Nothing is sent to the vendor.
func TestRelayedOversizedRequestIsRecorded(t *testing.T) {
	var called atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
	}))
	defer upstream.Close()
	u, _ := url.Parse(upstream.URL)
	mem := &event.Memory{}
	g := New(u, anthropic.Adapter{}, mem)
	defer g.Close()
	r := httptest.NewRequest("POST", "/relay/anthropic/v1/messages", &repeatReader{b: 'a', n: maxDecoded + 1})
	w := httptest.NewRecorder()
	g.ServeRelayed(w, r, Relayed{Session: "s1", Turn: "t_1", Exchange: "x-0123abcd-7", Path: "/v1/messages"})
	if w.Code != http.StatusRequestEntityTooLarge || called.Load() {
		t.Fatalf("answer %d, vendor called %t; want 413 and nothing forwarded", w.Code, called.Load())
	}
	if !g.Settle("s1", "t_1", 2*time.Second) {
		t.Fatal("the turn did not settle")
	}
	evs := mem.Events()
	if len(evs) != 1 || evs[0].Kind != event.CallRefused || evs[0].Status != http.StatusRequestEntityTooLarge ||
		evs[0].Error != oversizedRequest || evs[0].Exchange != "x-0123abcd-7" || evs[0].Turn != "t_1" ||
		evs[0].Call != "POST /v1/messages" {
		t.Fatalf("events %+v, want one call.refused under the runner's exchange x-0123abcd-7", evs)
	}
}

// TestReadFrameCapsEndlessLine: one SSE line that never ends is cut at the
// bound instead of growing in memory for the stream's whole life (443).
func TestReadFrameCapsEndlessLine(t *testing.T) {
	endless := strings.NewReader(strings.Repeat("a", maxFrame+1)) // one line, no newline
	br := bufio.NewReader(endless)
	frame, err := readFrame(br)
	if len(frame) > maxFrame {
		t.Errorf("readFrame grew an endless line to %d bytes; want it cut at %d", len(frame), maxFrame)
	}
	if err != errTooLarge {
		t.Errorf("readFrame error %v for an endless line; want %v", err, errTooLarge)
	}
}

// TestReadFrameAcrossChunkBoundaries: a data line whose content fills the
// reader's buffer exactly ends in a chunk that holds only its line feed, and
// the frame must still run to its blank line. The same for a line two buffers
// long, and for a CRLF line one byte short of a buffer.
func TestReadFrameAcrossChunkBoundaries(t *testing.T) {
	const size = 64 << 10
	for _, tc := range []struct {
		name  string
		line  string
		blank string
	}{
		{"exact buffer before LF", strings.Repeat("a", size), "\n"},
		{"two buffers before LF", strings.Repeat("a", 2*size), "\n"},
		{"one short of a buffer before CRLF", strings.Repeat("a", size-1), "\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			br := bufio.NewReaderSize(strings.NewReader(tc.line+tc.blank+"\n"), size)
			got, err := readFrame(br)
			if err != nil {
				t.Fatalf("readFrame: %v", err)
			}
			want := tc.line + tc.blank + "\n"
			if string(got) != want {
				t.Errorf("frame = %d bytes, want %d (the whole event); the line was cut at a chunk boundary", len(got), len(want))
			}
		})
	}
}

// TestTeeStopsTheCopyAtTheBound: a reply past maxDecoded stops growing the
// copy and reports it as over, so the call fails instead of being recorded
// from a partial reply.
func TestTeeStopsTheCopyAtTheBound(t *testing.T) {
	var got struct {
		raw  []byte
		cut  bool
		over bool
	}
	tr := &tee{rc: io.NopCloser(&repeatReader{b: 'a', n: maxDecoded + 1}), done: func(raw []byte, cut, over bool) {
		got.raw, got.cut, got.over = raw, cut, over
	}}
	buf := make([]byte, 64<<10)
	var n int64
	for {
		read, err := tr.Read(buf)
		n += int64(read)
		if err != nil {
			break
		}
	}
	if n != maxDecoded+1 {
		t.Fatalf("the agent got %d bytes, want the reply whole (%d)", n, maxDecoded+1)
	}
	if !got.over || len(got.raw) != maxDecoded || got.cut {
		t.Errorf("copy = %d bytes, cut=%v over=%v; want %d bytes, cut=false over=true", len(got.raw), got.cut, got.over, maxDecoded)
	}
}

// TestReadFrameReadsAFrameWhole: a frame under the bound is still read to its
// blank line, and the next frame follows.
func TestReadFrameReadsAFrameWhole(t *testing.T) {
	br := bufio.NewReader(strings.NewReader("event: a\ndata: {\"x\":1}\n\ndata: [DONE]\n\n"))
	for i, want := range []string{"event: a\ndata: {\"x\":1}\n\n", "data: [DONE]\n\n"} {
		got, err := readFrame(br)
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		if string(got) != want {
			t.Errorf("frame %d = %q, want %q", i, got, want)
		}
	}
}

// TestReadBoundedCutsAtTheBound: readBounded returns the first limit bytes and
// errTooLarge for a body past the bound; a body under it passes whole.
func TestReadBoundedCutsAtTheBound(t *testing.T) {
	got, err := readBounded(strings.NewReader(strings.Repeat("a", 11)), 10)
	if err != errTooLarge || len(got) != 10 {
		t.Errorf("readBounded past the bound = %d bytes, %v; want 10 bytes, %v", len(got), err, errTooLarge)
	}
	got, err = readBounded(strings.NewReader("exactly 10"), 10)
	if err != nil || string(got) != "exactly 10" {
		t.Errorf("readBounded at the bound = %q, %v; want the body whole", got, err)
	}
}

// TestGuardDoesNotParseAFrameCutAtTheBound: a frame the size check rejected is
// not evidence, even when the bytes before the cut include a terminal event.
// Parsing it would mark the reply complete and start an approval for a reply
// the agent never gets whole.
func TestGuardDoesNotParseAFrameCutAtTheBound(t *testing.T) {
	src := io.MultiReader(
		strings.NewReader(`data: {"type":"message_stop"}`+"\n"),
		&repeatReader{b: 'x', n: maxFrame}, // one endless line, no newline
	)
	b := &guardBody{g: &Gateway{}, br: bufio.NewReaderSize(src, 64<<10)}
	b.step()

	if b.complete {
		t.Error("a frame cut at the bound was parsed as the reply's terminal event")
	}
	if b.err != errTooLarge {
		t.Errorf("step error %v; want %v", b.err, errTooLarge)
	}
}

// repeatFrames streams prefix once, then frame over and over: a reply that
// opens a tool call and never closes it. It never returns io.EOF, and counts
// the bytes the guard read, so a test can say the guard stopped at its bound.
type repeatFrames struct {
	prefix     []byte
	frame      []byte
	prefixDone bool
	at         int
	read       int
}

func (r *repeatFrames) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		chunk := r.frame
		if !r.prefixDone {
			chunk = r.prefix
		}
		c := copy(p[n:], chunk[r.at:])
		n += c
		r.at += c
		if r.at == len(chunk) {
			r.at = 0
			r.prefixDone = true
		}
	}
	r.read += n
	return n, nil
}

// TestGuardBoundsAnUnfinishedToolInput: a streamed tool_use block that never
// closes must not hold every frame and input delta for the stream's whole
// life. The guard stops at maxRetained, fails the call with the size error,
// passes none of the open block on, and drops what it held (443).
func TestGuardBoundsAnUnfinishedToolInput(t *testing.T) {
	first := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{}}\n\n"
	frame := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"" +
		strings.Repeat("a", 16<<10) + "\"}}\n\n"
	prefix := first +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"tu_1\",\"name\":\"Bash\",\"input\":{}}}\n\n"
	src := &repeatFrames{prefix: []byte(prefix), frame: []byte(frame)}
	g := New(nil, anthropic.Adapter{}, &event.Memory{})
	body := g.guardReply(context.Background(), &exchange{id: "x-1", session: "s1", turn: "t_1"}, Rules{Forbid: []string{"git push"}}, nil, io.NopCloser(src), nil)

	var got int
	var err error
	for err == nil {
		var n int
		n, err = body.Read(make([]byte, 4096))
		got += n
	}
	if err != errTooLarge {
		t.Fatalf("an unfinished tool_use block ended with %v; want %v", err, errTooLarge)
	}
	if got != len(first) {
		t.Errorf("the guard passed %d bytes; want only the first frame (%d), nothing of the open block", got, len(first))
	}
	if src.read >= maxDecoded || src.read < maxRetained/4 {
		t.Errorf("the guard read %d bytes of an endless stream; want it to stop at its %d-byte bound", src.read, maxRetained)
	}
	b := body.(*guardBody)
	if len(b.held) != 0 || len(b.open) != 0 || b.retained != 0 {
		t.Errorf("the guard kept %d frames, %d open calls, %d bytes; want all dropped", len(b.held), len(b.open), b.retained)
	}
}

// TestGuardOverflowEndsTheCallEvenAtEOF: the frame that passes the retained
// bound can arrive with the read's own EOF. The size error must stand, not be
// replaced by a clean end for a reply the agent never got whole, and nothing
// may be recorded as if the reply completed (443).
func TestGuardOverflowEndsTheCallEvenAtEOF(t *testing.T) {
	partial := strings.Repeat("a", 33<<20) // with its own frame, past half of maxRetained
	stream := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"tu_1\",\"name\":\"Bash\",\"input\":{}}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"" + partial + "\"}}\n" // no blank line: EOF ends it
	g := New(nil, anthropic.Adapter{}, &event.Memory{})
	b := g.guardReply(context.Background(), &exchange{id: "x-1", session: "s1", turn: "t_1"}, Rules{Forbid: []string{"git push"}}, nil, io.NopCloser(strings.NewReader(stream)), nil)
	if _, err := io.ReadAll(b); err != errTooLarge {
		t.Fatalf("the reply ended with %v; want %v", err, errTooLarge)
	}
	if gb := b.(*guardBody); gb.err != errTooLarge {
		t.Errorf("the guard's error is %v; want %v", gb.err, errTooLarge)
	}
}

// TestGuardRetainedIsReleasedWhenACallCloses: a closed tool call gives back
// its input and its frames, so a reply of many small calls is not counted as
// one long hold (443).
func TestGuardRetainedIsReleasedWhenACallCloses(t *testing.T) {
	stream := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"tu_1\",\"name\":\"Bash\",\"input\":{}}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"command\\\":\\\"ls\\\"}\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	g := New(nil, anthropic.Adapter{}, &event.Memory{})
	body := g.guardReply(context.Background(), &exchange{id: "x-1", session: "s1", turn: "t_1"}, Rules{Forbid: []string{"git push"}}, nil, io.NopCloser(strings.NewReader(stream)), nil)
	io.ReadAll(body)
	b := body.(*guardBody)
	if b.err != io.EOF {
		t.Fatalf("the reply ended with %v; want EOF", b.err)
	}
	if b.retained != 0 {
		t.Errorf("the guard still counts %d retained bytes after the call closed and the reply ended; want 0", b.retained)
	}
}

// guardOverflowStream builds an Anthropic reply whose tool_use block never
// closes, so the guard retains every frame after it. The terminal frame is
// padded so the guard's retained total crosses maxRetained only when it reads
// that frame: the terminal event the adapter needs a stop reason from is the
// one the guard drops. The whole stream stays under maxDecoded, so the tee's
// copy does not go over its bound — this is the guard's failure alone, the one
// finish could not see before end carried the outcome.
func guardOverflowStream() (stream string, before, stopLen, total int) {
	head := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-x\",\"usage\":{\"input_tokens\":5}}}\n\n"
	open := "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"tu_1\",\"name\":\"Bash\",\"input\":{}}}\n\n"
	delta := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"" +
		strings.Repeat("a", maxRetained/2-1024) + "\"}}\n\n"
	stopReason := "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":2}}\n\n"
	core := "event: message_stop\ndata: {\"type\":\"message_stop\"}\n"
	// Before the terminal frame: the open frame, the delta counted both as
	// input and as its held frame, and the message_delta frame.
	before = len(open) + (maxRetained/2 - 1024) + len(delta) + len(stopReason)
	// Comment lines pad the terminal frame past the remaining room, so the
	// crossing lands on message_stop and no earlier frame.
	stop := core + strings.Repeat(": pad\n", (maxRetained-before+2048)/len(": pad\n")+1) + "\n"
	stream = head + open + delta + stopReason + stop
	return stream, before, len(stop), len(stream)
}

// TestGuardEndCarriesASizeAbort: the guard's own retained data can overflow
// maxRetained while the tee's copy is still under maxDecoded. end must carry
// that abort, so finish fails the exchange instead of recording a reply the
// agent never got whole; a clean end must stay nil (443).
func TestGuardEndCarriesASizeAbort(t *testing.T) {
	stream, before, stopLen, total := guardOverflowStream()
	if before >= maxRetained {
		t.Fatalf("the stream overflows before its terminal frame: %d retained, bound %d", before, maxRetained)
	}
	if before+stopLen <= maxRetained {
		t.Fatalf("the terminal frame does not cross the bound: %d + %d <= %d", before, stopLen, maxRetained)
	}
	if total >= maxDecoded {
		t.Fatalf("the tee's copy is %d bytes, over its %d bound; the case must be the guard's alone", total, maxDecoded)
	}

	tr := &tee{rc: io.NopCloser(strings.NewReader(stream)), done: func([]byte, bool, bool) {}}
	g := New(nil, anthropic.Adapter{}, &event.Memory{})
	var got error
	called := 0
	body := g.guardReply(context.Background(), &exchange{id: "x-1", session: "s1", turn: "t_1"},
		Rules{Forbid: []string{"git push"}}, nil, tr, func(err error) { called++; got = err })
	if _, err := io.ReadAll(body); err != errTooLarge {
		t.Fatalf("the guarded reply ended with %v; want %v", err, errTooLarge)
	}
	if called != 1 {
		t.Errorf("end ran %d times; want once", called)
	}
	if !errors.Is(got, errTooLarge) {
		t.Errorf("end got %v; want %v", got, errTooLarge)
	}
	if tr.over {
		t.Errorf("the tee's copy went over its bound; this case must fail on the guard's retained data alone")
	}
}

// TestGuardEndStaysNilOnACleanEnd: a reply that ends without a size abort
// passes nil to end, so finish records it as today.
func TestGuardEndStaysNilOnACleanEnd(t *testing.T) {
	stream := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-x\",\"usage\":{\"input_tokens\":5}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

	tr := &tee{rc: io.NopCloser(strings.NewReader(stream)), done: func([]byte, bool, bool) {}}
	g := New(nil, anthropic.Adapter{}, &event.Memory{})
	var got error
	called := 0
	body := g.guardReply(context.Background(), &exchange{id: "x-1", session: "s1", turn: "t_1"},
		Rules{Forbid: []string{"git push"}}, nil, tr, func(err error) { called++; got = err })
	if _, err := io.ReadAll(body); err != nil {
		t.Fatalf("the clean reply ended with %v; want no error", err)
	}
	if called != 1 || got != nil {
		t.Errorf("end ran %d times with %v; want once with nil", called, got)
	}
}

// TestGuardOverflowBeforeTheStopIsRecordedAsOversized: a reply the guard drops
// its terminal frame from must fail its one call, not be recorded whole from
// the tee's copy — the copy can hold message_stop the agent never got, and the
// adapter reads the copy. No tool.requested is recorded for the dropped frames
// (443, CodeRabbit architecture finding on aab8527).
func TestGuardOverflowBeforeTheStopIsRecordedAsOversized(t *testing.T) {
	stream, _, _, _ := guardOverflowStream()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, stream)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}))
	defer upstream.Close()
	u, _ := url.Parse(upstream.URL)
	mem := &event.Memory{}
	g := New(u, anthropic.Adapter{}, mem)
	g.SetGuard(guardFunc(func(string, string) []string { return []string{"git push"} }))
	srv := httptest.NewServer(g)
	defer func() { srv.Close(); g.Close() }()

	req, _ := http.NewRequest("POST", srv.URL+"/s/s1/t/t_1/v1/messages", strings.NewReader(okRequest))
	resp, err := rawClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if strings.Contains(string(got), "message_stop") {
		t.Error("the agent got the terminal frame the guard dropped")
	}
	settled(t, g, "s1", "t_1")
	evs := mem.Events()
	r := responded(t, evs)
	if !strings.Contains(r.Error, oversizedReply) {
		t.Errorf("model.responded error %q; want %q", r.Error, oversizedReply)
	}
	for _, e := range evs {
		if e.Kind == event.ToolRequested {
			t.Errorf("a tool.requested was recorded for frames the guard never delivered: %+v", evs)
			break
		}
	}
}
