package gateway

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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

// TestReadFrameCapsEndlessLine: one SSE line that never ends is cut at the
// bound instead of growing in memory for the stream's whole life (443).
func TestReadFrameCapsEndlessLine(t *testing.T) {
	const endless = 16 << 20 // one line, no newline, then EOF
	br := bufio.NewReader(strings.NewReader(strings.Repeat("a", endless)))
	frame, err := readFrame(br)
	if len(frame) > maxFrame {
		t.Errorf("readFrame grew an endless line to %d bytes; want it cut at %d", len(frame), maxFrame)
	}
	if err != errTooLarge {
		t.Errorf("readFrame error %v for an endless line; want %v", err, errTooLarge)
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
