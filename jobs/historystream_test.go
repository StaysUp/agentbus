package jobs

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/store"
)

// countingReader is a store that counts the reads a walk makes of each call.
type countingReader struct {
	*store.Store
	calls, replies, pieces atomic.Int64
}

func (c *countingReader) CallContext(x string, full bool) (store.CallContext, bool, error) {
	c.calls.Add(1)
	return c.Store.CallContext(x, full)
}

func (c *countingReader) Reply(x string) (body.Reply, bool, error) {
	c.replies.Add(1)
	return c.Store.Reply(x)
}

func (c *countingReader) KeptPiece(h string) ([]byte, bool, error) {
	c.pieces.Add(1)
	return c.Store.KeptPiece(h)
}

// manyCalls records a turn of n calls, each with a reply of its own of size
// bytes and a request of the turn's one system piece and its own message.
func manyCalls(t *testing.T, n, size int) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Now().UTC()
	evs := []event.Event{{ID: "ts", Kind: event.TurnStarted, Session: "s", Turn: "t1", Time: now, Text: "p"}}
	for i := range n {
		x := fmt.Sprintf("x-%04d", i)
		evs = append(evs,
			event.Event{ID: "rq-" + x, Kind: event.ModelRequested, Session: "s", Turn: "t1", Exchange: x, Time: now},
			event.Event{ID: "rs-" + x, Kind: event.ModelResponded, Session: "s", Turn: "t1", Exchange: x, Time: now, Status: 200, StopReason: "tool_use"})
		msg := fmt.Sprintf(`{"role":"user","content":"call %d"}`, i)
		if err := st.KeepCall(body.Call{Exchange: x, Session: "s", Vendor: "anthropic", Time: now, Size: 10, Request: body.Request{
			Top: json.RawMessage(`{"model":"m"}`), Pieces: []body.Piece{{Kind: body.System, JSON: json.RawMessage(`{"type":"text","text":"sys"}`)},
				{Kind: body.Message, Label: "user", JSON: json.RawMessage(msg)}}}}); err != nil {
			t.Fatal(err)
		}
		text := fmt.Sprintf("%04d", i) + strings.Repeat("r", size)
		if err := st.KeepReply(body.Reply{Exchange: x, Status: 200, Stop: "tool_use", Time: now,
			Message: json.RawMessage(`{"role":"assistant","content":[{"type":"text","text":"` + text + `"}]}`)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.AppendOnceAll(evs); err != nil {
		t.Fatal(err)
	}
	return st
}

// A turn of 600 calls with a reply each of its own: one walk reads each call
// and each reply once, and each piece once, whatever the stream's size
// (review of #1043: each page read the earlier calls again, 8,699 call
// reads for 600 calls).
func TestAWalkReadsEachCallOnce(t *testing.T) {
	const n = 600
	c := &countingReader{Store: manyCalls(t, n, 4<<10)}
	lines, calls, bytes := 0, 0, 0
	err := Stream(c, HistoryRead{Op: ReadTurnRecord, Session: "s", Turn: "t1"}, func(e HistoryEntry) error {
		lines++
		if e.Call != nil {
			calls++
		}
		b, _ := json.Marshal(e)
		bytes += len(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d lines, %d bytes", lines, bytes)
	if calls != n || c.calls.Load() != n || c.replies.Load() != n {
		t.Fatalf("%d calls sent, %d call reads and %d reply reads, want %d each", calls, c.calls.Load(), c.replies.Load(), n)
	}
	// The one system piece and each call's own message; each reply's bytes
	// come with its reply read.
	if got := c.pieces.Load(); got != n+1 {
		t.Fatalf("%d piece reads, want %d", got, n+1)
	}
}
