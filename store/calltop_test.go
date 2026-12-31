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
	var topHash, topList []byte
	if err := s.r.QueryRow(`SELECT top, top_list FROM calls WHERE exchange = 'x-1'`).Scan(&topHash, &topList); err != nil {
		t.Fatal(err)
	}
	if skel, err := readRun(s.r, topHash); err != nil || string(skel) != `{"model":"m","list":[0,0,"small"],"stream":true}` {
		t.Errorf("the row's top is %s, %v", skel, err)
	}
	if refs, err := readTopList(s.r, topList); err != nil || len(refs) != 2 || refs[0].hash != refs[1].hash {
		t.Errorf("the top's list is %v, %v: want the one value twice", refs, err)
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

// A row that names a run or a piece the store lacks, or that is not
// readable, fails the read; it never reads as a top with a placeholder in it,
// or as a shorter list.
func TestCallWithBrokenListsFails(t *testing.T) {
	missing := append([]byte{1}, make([]byte, 32)...) // one entry, in a run nobody keeps
	for i, q := range []struct {
		set string
		arg []byte
	}{{"top", missing[1:]}, {"top_list", missing}, {"top_list", []byte{0x80}}, {"list", missing}, {"list", []byte{0x80}}, {"list", []byte{1}}, {"list", nil}} {
		s := open(t, filepath.Join(t.TempDir(), "events.db"))
		c := call("x-1", `{"role":"user","content":"a"}`)
		if err := s.KeepCall(c); err != nil {
			t.Fatal(err)
		}
		if q.arg == nil { // an entry more than its run holds
			q.arg = []byte{2}
			if _, err := s.w.Exec(`UPDATE calls SET list = CAST(? || substr(list, 2) AS BLOB)`, q.arg); err != nil {
				t.Fatal(err)
			}
		} else if _, err := s.w.Exec(`UPDATE calls SET `+q.set+` = ?`, q.arg); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.CallContext("x-1", true); err == nil {
			t.Errorf("%d: %s %x read with no error", i, q.set, q.arg)
		}
		if q.set == "top" || q.arg[0] == 2 {
			continue // what the call names can still be read whole
		}
		if _, err := s.SweepPieces(); err == nil {
			t.Errorf("%d: %s %x: a sweep went on past a list it cannot read", i, q.set, q.arg)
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
		// Before: the whole top in the row, and each new request piece once.
		before += len(top)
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
	rows := count(t, s, `SELECT SUM(LENGTH(top) + LENGTH(top_list) + LENGTH(list)) FROM calls`) +
		count(t, s, `SELECT SUM(LENGTH(bytes)) FROM call_runs`)
	pieces := count(t, s, `SELECT SUM(size) FROM pieces`)
	now := rows + pieces
	t.Logf("%d calls: before %d bytes (%d a call), now %d bytes (%d a call: rows %d, pieces %d)",
		calls, before, before/calls, now, now/calls, rows, pieces)
	// 100 calls of ~535-byte entries: 2.79 MB before, 0.28 MB now
	// (2026-12-10), and less since a call names runs of 32 entries. Hold it to
	// a tenth.
	if now*10 > before {
		t.Errorf("now %d bytes is more than a tenth of before %d", now, before)
	}
}
