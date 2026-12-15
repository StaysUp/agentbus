//go:build integration

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/staysup/agentbus/cockpit"
	"github.com/staysup/agentbus/testwait"
)

// publicDeadlines records the deadline of each public reply the server
// begins, for the test's life, and answers the latest, zero before the
// first.
func publicDeadlines(t *testing.T) func() time.Time {
	var mu sync.Mutex
	var last time.Time
	saved := publicBound
	publicBound = func(until time.Time) {
		mu.Lock()
		defer mu.Unlock()
		if until.After(last) {
			last = until
		}
	}
	t.Cleanup(func() { publicBound = saved })
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return last
	}
}

// pastPublicDeadline waits until the server has begun a public reply with a
// deadline later than after, and that deadline has passed: the server has
// given up on a reader that never read. It returns the deadline, the after of
// the next connection's wait.
func pastPublicDeadline(t *testing.T, deadline func() time.Time, after time.Time) time.Time {
	t.Helper()
	testwait.Until(t, "a public reply to begin", func() bool { return deadline().After(after) })
	d := deadline()
	testwait.Past(t, "the public reply's deadline", d)
	return d
}

// A caller that asks for a public reply and never reads it holds the
// connection publicWait at most: the server stops writing and closes it.
// Without the write deadline it would wait for the reader for good.
func TestNeverReadingClientIsLetGo(t *testing.T) {
	// Not parallel: it sets publicWait, which every service in this process reads.
	big := bytes.Repeat([]byte("x"), 4<<20)
	saved, savedWait := cockpitFiles, publicWait
	cockpitFiles = cockpit.New(fstest.MapFS{
		"index.html":      {Data: []byte("<!doctype html><html><head></head><body></body></html>")},
		"assets/big-1.js": {Data: big},
	})
	publicWait = time.Second
	svc := startService(t, t.TempDir(), "http://127.0.0.1:1")
	t.Cleanup(func() { cockpitFiles, publicWait = saved, savedWait })
	deadline := publicDeadlines(t)
	var seen time.Time // the last connection's deadline

	for _, tc := range []struct {
		path string
		size int
	}{
		{"/assets/big-1.js", len(big)},
		{"/docs/redoc.standalone.js", 1 << 20},
	} {
		const asks = 16
		c, err := net.Dial("tcp", svc.addr)
		if err != nil {
			t.Fatal(err)
		}
		for range asks {
			fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\n\r\n", tc.path, svc.addr)
		}
		// Read nothing until the server has given up. A server that waited
		// for the reader for good never ends this read.
		seen = pastPublicDeadline(t, deadline, seen)
		n, _ := io.Copy(io.Discard, c)
		c.Close()
		// The server closes it: an end of file, or a reset for the bytes
		// it never sent.
		if n >= int64(asks*tc.size) {
			t.Errorf("%s: all %d replies were written (%d bytes); the server waited for the reader", tc.path, asks, n)
		}
	}
}

// A caller that pipelines many small public replies on one connection and
// never reads holds it publicWait at most. Each reply fits net/http's buffer,
// so the handler returns before anything is written and the flush comes
// after it: the write deadline must still hold then. A reply without a token
// closes its connection, so the pipelined requests after the first are never
// served.
func TestPipelinedSmallPublicRepliesAreLetGo(t *testing.T) {
	// Not parallel: it sets publicWait, which every service in this process reads.
	saved, savedWait := cockpitFiles, publicWait
	cockpitFiles = cockpit.New(fstest.MapFS{
		"index.html":        {Data: []byte("<!doctype html><html><head></head><body></body></html>")},
		"assets/small-1.js": {Data: bytes.Repeat([]byte("y"), 512)},
	})
	publicWait = time.Second
	svc := startService(t, t.TempDir(), "http://127.0.0.1:1")
	t.Cleanup(func() { cockpitFiles, publicWait = saved, savedWait })
	deadline := publicDeadlines(t)

	c, err := net.Dial("tcp", svc.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// Enough replies to fill both sockets' buffers many times over. The
	// writes go on in the background, since the server may stop reading.
	req := []byte(fmt.Sprintf("GET /assets/small-1.js HTTP/1.1\r\nHost: %s\r\n\r\n", svc.addr))
	go func() {
		batch := bytes.Repeat(req, 1000)
		for range 100 {
			if _, err := c.Write(batch); err != nil {
				return
			}
		}
	}()
	// A server that held the connection for good never ends this read.
	pastPublicDeadline(t, deadline, time.Time{})
	n, _ := io.Copy(io.Discard, c)
	// One reply, then the close: well under two replies' worth.
	if n > 4096 {
		t.Errorf("%d bytes were written on a connection that should have closed after one reply", n)
	}
}

// A public reply never shares its connection, so a token's request after it
// goes on a new one and a stream there outlives publicWait.
func TestTokenRequestAfterPublicReplyIsUnaffected(t *testing.T) {
	// Not parallel: it sets publicWait, which every service in this process reads.
	saved := publicWait
	publicWait = time.Second
	t.Cleanup(func() { publicWait = saved })
	deadline := publicDeadlines(t)
	home := t.TempDir()
	svc := startService(t, home, "http://127.0.0.1:1")
	tok := readToken(t, home)
	client := &http.Client{Transport: &http.Transport{TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{}}}
	defer client.CloseIdleConnections()
	base := "http://" + svc.addr

	resp, err := client.Get(base + "/docs/llms.txt")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !resp.Close {
		t.Fatalf("public reply: status %d, close %v; want 200 and close", resp.StatusCode, resp.Close)
	}

	reused := true
	ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) { reused = i.Reused }})
	r, _ := http.NewRequestWithContext(ctx, "GET", base+"/api/v0/events", nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	stream, err := client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	if stream.StatusCode != http.StatusOK {
		t.Fatalf("stream: status %d", stream.StatusCode)
	}
	if reused {
		t.Fatal("the token's stream reused the public reply's connection")
	}

	// Past the public reply's deadline, an event posted now still arrives
	// on the stream.
	pastPublicDeadline(t, deadline, time.Time{})
	post, _ := http.NewRequest("POST", base+"/api/v0/events", strings.NewReader(`{"kind":"x.public.after","session":"default"}`))
	post.Header.Set("Authorization", "Bearer "+tok)
	pr, err := http.DefaultClient.Do(post)
	if err != nil {
		t.Fatal(err)
	}
	pr.Body.Close()
	if pr.StatusCode != http.StatusCreated {
		t.Fatalf("post: status %d", pr.StatusCode)
	}
	sc := bufio.NewScanner(stream.Body)
	for sc.Scan() {
		if strings.Contains(sc.Text(), "x.public.after") {
			return
		}
	}
	t.Fatalf("the stream ended before the event arrived: %v", sc.Err())
}
