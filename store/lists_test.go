package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
)

// putCall writes a call's row and runs through tx, with a top and pieces the
// record holds already: a test's way to build many calls fast.
func putCall(s *Store, tx *sql.Tx, exchange, session string, at int64, top string, refs []pieceRef) error {
	skeleton, tops := body.SplitTop([]byte(top))
	if len(tops) > 0 {
		panic("putCall takes a small top")
	}
	f, err := formOf(skeleton, nil, refs)
	if err != nil {
		return err
	}
	if err := s.keepRuns(tx, f.runs); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO calls(exchange, session, vendor, time, size, top, top_list, list) VALUES(?, ?, 'anthropic', ?, 0, ?, ?, ?)`,
		exchange, session, at, f.top, f.topList, f.list)
	return err
}

// listCall is call k of a session: fixed pieces first, then a conversation of
// n messages that grows from call to call, and a top with a list of values.
func listCall(x string, n int) body.Call {
	var ps []body.Piece
	for i := range n {
		ps = append(ps, body.Piece{Kind: body.Message, Label: fmt.Sprintf("r%d", i%3), JSON: json.RawMessage(fmt.Sprintf(`{"n":%d,"é":"%s"}`, i/2, strings.Repeat("é", i%7)))})
	}
	var tops []string
	for i := range n {
		tops = append(tops, fmt.Sprintf(`"%d %s"`, i, strings.Repeat("v", 2*body.TopInline)))
	}
	return body.Call{Exchange: x, Session: "s1", Vendor: "anthropic", Time: time.Unix(0, int64(n)), Size: n,
		Request: body.Request{Top: json.RawMessage(`{"model":"m","l":[` + strings.Join(tops, " , ") + `] }`), Pieces: ps}}
}

// A call of any length reads back byte for byte: whole, and piece by piece.
func TestCallReadsBackThroughRuns(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	for _, n := range []int{0, 1, 31, 32, 33, 63, 64, 65, 100} {
		x := fmt.Sprintf("x-%d", n)
		c := listCall(x, n)
		if err := s.KeepCall(c); err != nil {
			t.Fatal(err)
		}
		got, ok, err := s.CallContext(x, true)
		if err != nil || !ok || string(got.Request) != string(c.Top) || len(got.Pieces) != n {
			t.Fatalf("%d pieces: %d read, %v %v, top the same: %v", n, len(got.Pieces), ok, err, string(got.Request) == string(c.Top))
		}
		for i, p := range c.Pieces {
			one, count, err := s.CallPiece(x, i, false)
			for _, g := range []Piece{got.Pieces[i], one} {
				if err != nil || count != n || g.Kind != p.Kind || g.Label != p.Label || g.Hash != p.Hash() || g.Size != len(p.JSON) || string(g.JSON) != string(p.JSON) {
					t.Fatalf("piece %d of %d: %+v, %d, %v; want %+v", i, n, g, count, err, p)
				}
			}
		}
		for _, i := range []int{-1, n} {
			if _, count, err := s.CallPiece(x, i, false); !errors.Is(err, ErrNoPiece) || count != n {
				t.Fatalf("piece %d of %d: %d, %v", i, n, count, err)
			}
		}
	}
}

// A call that repeats the one before it adds only the runs that changed: the
// last of each list, and its row grows by a hash for each 32 entries.
func TestCallsShareRuns(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	if err := s.KeepCall(listCall("x-1", 100)); err != nil {
		t.Fatal(err)
	}
	// A skeleton, and two lists of 100 entries.
	if n := count(t, s, `SELECT COUNT(*) FROM call_runs`); n != 1+4+4 {
		t.Fatalf("%d runs, want 9", n)
	}
	if err := s.KeepCall(listCall("x-2", 101)); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM call_runs`); n != 9+3 {
		t.Fatalf("%d runs, want 3 more: the skeleton and the last run of each list", n)
	}
	if n := count(t, s, `SELECT LENGTH(top) + LENGTH(top_list) + LENGTH(list) FROM calls WHERE exchange = 'x-2'`); n != 32+2*(1+4*32) {
		t.Fatalf("a call's row holds %d bytes of lists", n)
	}
}

// A run and the call that names it are one write: a stop between them leaves
// neither.
func TestRunIsWrittenWithItsCall(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	if _, err := s.w.Exec(`CREATE TRIGGER stop BEFORE INSERT ON calls BEGIN SELECT RAISE(ABORT, 'stopped'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepCall(listCall("x-1", 40)); err == nil {
		t.Fatal("the call was kept")
	}
	if n := count(t, s, `SELECT (SELECT COUNT(*) FROM call_runs) + (SELECT COUNT(*) FROM pieces) + (SELECT COUNT(*) FROM calls)`); n != 0 {
		t.Fatalf("%d rows are left of a call that was not kept", n)
	}
}

// A sweep takes the runs no call names and no other: not one a call names,
// nor one a call kept while the sweep ran names again.
func TestSweepKeepsNamedRuns(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	for _, n := range []int{40, 70, 90} {
		if err := s.KeepCall(listCall(fmt.Sprintf("x-%d", n), n)); err != nil {
			t.Fatal(err)
		}
	}
	runs := count(t, s, `SELECT COUNT(*) FROM call_runs`)
	if _, err := s.SweepPieces(); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM call_runs`); n != runs {
		t.Fatalf("a sweep took %d runs calls name", runs-n)
	}
	// Two calls go. The first is kept again once the sweep has read what the
	// calls name, so its runs look unnamed to it.
	if _, err := s.w.Exec(`DELETE FROM calls WHERE exchange IN ('x-70', 'x-90')`); err != nil {
		t.Fatal(err)
	}
	s.sweepRead = func() {
		if err := s.KeepCall(listCall("x-70", 70)); err != nil {
			t.Error(err)
		}
	}
	gone, err := s.SweepPieces()
	if err != nil || gone == 0 {
		t.Fatalf("swept %d pieces, %v", gone, err)
	}
	// Of the 90-entry call go its skeleton and the last run of each list.
	if n := count(t, s, `SELECT COUNT(*) FROM call_runs`); n != runs-3 {
		t.Fatalf("%d runs after the sweep, want %d", n, runs-3)
	}
	for _, n := range []int{40, 70} {
		c := listCall(fmt.Sprintf("x-%d", n), n)
		got, ok, err := s.CallContext(c.Exchange, true)
		if err != nil || !ok || string(got.Request) != string(c.Top) || len(got.Pieces) != n {
			t.Fatalf("call of %d after the sweep: %v %v", n, ok, err)
		}
	}
}
