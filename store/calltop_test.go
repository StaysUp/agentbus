package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/body"
)

// A call's large top values are kept as pieces, once each, and the call
// reads back with its top byte for byte.
func TestKeepCallSplitsTheTop(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	long := `"` + strings.Repeat("v", 2*body.TopInline) + `"`
	top := `{"model":"m","list":[` + long + `,` + long + `,"small"],"stream":true}`
	c := call("x-1", `{"role":"user","content":"a"}`)
	c.Top = json.RawMessage(top)
	if err := s.KeepCall(c); err != nil {
		t.Fatal(err)
	}
	var skel string
	var refs []byte
	if err := s.r.QueryRow(`SELECT top, top_pieces FROM calls WHERE exchange = 'x-1'`).Scan(&skel, &refs); err != nil {
		t.Fatal(err)
	}
	if skel != `{"model":"m","list":[0,0,"small"],"stream":true}` {
		t.Errorf("the row's top is %s", skel)
	}
	if len(refs) != 2*(1+32) {
		t.Errorf("top_pieces is %d bytes, want two offsets and hashes", len(refs))
	}
	// The message and the one long value, each once.
	if n := count(t, s, `SELECT COUNT(*) FROM pieces`); n != 2 {
		t.Errorf("%d pieces, want 2", n)
	}
	got, found, err := s.CallContext("x-1", true)
	if err != nil || !found || string(got.Request) != top {
		t.Fatalf("read back %s, %v %v", got.Request, found, err)
	}
	// Without full, the top is whole too: a client reads it either way.
	if got, _, _ := s.CallContext("x-1", false); string(got.Request) != top {
		t.Errorf("read back without full: %s", got.Request)
	}
}

// A store from before top_pieces gains the column when it opens, and a call
// kept before reads as it did: its top whole, as kept.
func TestCallFromBeforeTopPiecesReadsUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.db")
	s := open(t, path)
	long := `"` + strings.Repeat("o", 2*body.TopInline) + `"`
	oldTop := `{"model":"m","list":[` + long + `]}`
	// The calls table as it was: no top_pieces, and the old insert.
	if _, err := s.w.Exec(`ALTER TABLE calls DROP COLUMN top_pieces`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.w.Exec(`INSERT INTO calls(exchange, session, vendor, time, size, top, pieces) VALUES('x-old', 's1', 'anthropic', 1, 1, ?, '[]')`, oldTop); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open(t, path)
	got, found, err := s.CallContext("x-old", true)
	if err != nil || !found || string(got.Request) != oldTop {
		t.Fatalf("old call read back %s, %v %v", got.Request, found, err)
	}
	var n int
	if err := s.r.QueryRow(`SELECT COUNT(*) FROM calls WHERE top_pieces IS NULL`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("old row's top_pieces: %d NULL, %v", n, err)
	}
	// Opening again adds nothing and fails nothing.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open(t, path)
	// A new call in the same store is split.
	c := call("x-new")
	c.Top = json.RawMessage(oldTop)
	if err := s.KeepCall(c); err != nil {
		t.Fatal(err)
	}
	if got, _, err := s.CallContext("x-new", true); err != nil || string(got.Request) != oldTop {
		t.Fatalf("new call read back %s, %v", got.Request, err)
	}
}

// A row whose top_pieces names a piece the store lacks, or is not readable,
// fails the read; it never reads as a top with a placeholder in it.
func TestCallWithBrokenTopPiecesFails(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	missing := make([]byte, 33) // offset 0, a hash nobody keeps
	for i, refs := range [][]byte{missing, {0x80}} {
		x := fmt.Sprintf("x-%d", i)
		if _, err := s.w.Exec(`INSERT INTO calls(exchange, session, vendor, time, size, top, pieces, top_pieces) VALUES(?, 's1', 'anthropic', 1, 1, '0', '[]', ?)`, x, refs); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.CallContext(x, true); err == nil {
			t.Errorf("top_pieces %x read with no error", refs)
		}
	}
}

// growingTop is call k's top in a session that resends a growing list in its
// top on every call, as Claude Code's safeguards did on 2026-12-09: about 535
// bytes an entry, one entry more each call, and small facts after it.
func growingTop(k int) json.RawMessage {
	var entries []string
	for i := 0; i < k; i++ {
		entries = append(entries, fmt.Sprintf(`{"tool_use_ids":["toolu_%04d"],"context":%q}`, i,
			fmt.Sprintf("entry %d: ", i)+strings.Repeat("the agent read a file and ran a command. ", 12)))
	}
	return json.RawMessage(`{"model":"claude-x","max_tokens":32000,"stream":true,"safeguards":[{"type":"s","classifier_context":{"v":1,"prior_turn_context":[` +
		strings.Join(entries, ",") + `],"classifier_facts":"` + strings.Repeat("f", 29) + `"}}]}`)
}

// What 100 calls of a growing session add to calls and pieces, with the top
// kept whole (before) and split (now). Before, each call's row held the whole
// list, so the bytes grew with the square of the calls; now each entry is
// kept once and a call's row holds its offset and hash.
func TestGrowingTopStoresEachEntryOnce(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	const calls = 100
	before := 0
	seen := map[string]bool{}
	for k := 1; k <= calls; k++ {
		top := growingTop(k)
		msg := fmt.Sprintf(`{"role":"user","content":"message %d"}`, k)
		c := call(fmt.Sprintf("x-%03d", k), msg)
		c.Top = top
		// Before: the whole top in the row, the piece list, and each new
		// request piece once.
		list, _ := json.Marshal([]pieceRef{{Hash: c.Pieces[0].Hash(), Kind: c.Pieces[0].Kind, Label: c.Pieces[0].Label}})
		before += len(top) + len(list)
		if h := c.Pieces[0].Hash(); !seen[h] {
			seen[h] = true
			before += len(msg)
		}
		if err := s.KeepCall(c); err != nil {
			t.Fatal(err)
		}
		if got, _, err := s.CallContext(c.Exchange, true); err != nil || !bytes.Equal(got.Request, top) {
			t.Fatalf("call %d read back wrong: %v", k, err)
		}
	}
	rows := count(t, s, `SELECT SUM(LENGTH(top) + LENGTH(pieces) + COALESCE(LENGTH(top_pieces), 0)) FROM calls`)
	pieces := count(t, s, `SELECT SUM(size) FROM pieces`)
	now := rows + pieces
	t.Logf("%d calls: before %d bytes (%d a call), now %d bytes (%d a call: rows %d, pieces %d)",
		calls, before, before/calls, now, now/calls, rows, pieces)
	// 100 calls of ~535-byte entries: 2.79 MB before, 0.28 MB now
	// (2026-12-10). Each call's row still names every entry (33 bytes
	// each), so the rows grow with the square of the calls, 16 times
	// slower. Hold it to a fifth.
	if now*5 > before {
		t.Errorf("now %d bytes is more than a fifth of before %d", now, before)
	}
}
