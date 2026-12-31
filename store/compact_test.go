package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
)

// bigTop is a request top with values large enough for SplitTop to take out.
func bigTop(n int) string {
	tools := make([]string, 3)
	for i := range tools {
		tools[i] = fmt.Sprintf(`{"name":"tool%d","description":%q}`, i, strings.Repeat(fmt.Sprintf("does thing %d. ", i), 20))
	}
	return fmt.Sprintf(`{"model":"claude-x","max_tokens":%d,"tools":[%s],"metadata":{"note":%q}}`, 1000+n, strings.Join(tools, ","), strings.Repeat("n", 300))
}

// buildRecord makes a record at path with calls, pieces and a run that no
// call names, replies, an alias, a waiting piece, a plan reading and a filled
// search index. Turns t0..t{turns-1} of session s.
func buildRecord(t *testing.T, path string, turns int) {
	t.Helper()
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_765_000_000, 0).UTC()
	for i := range turns {
		turn := fmt.Sprintf("t%d", i)
		x := "x-" + turn
		for _, e := range []event.Event{
			{ID: "s-" + turn, Kind: event.TurnStarted, Session: "s", Turn: turn, Time: now},
			{ID: "q-" + turn, Kind: event.ModelRequested, Session: "s", Turn: turn, Exchange: x, Time: now},
			{ID: "r-" + turn, Kind: event.ModelResponded, Session: "s", Turn: turn, Exchange: x, Time: now},
			{ID: "p-" + turn, Kind: event.ModelRequested, Session: "s", Run: turn, Probe: true, Exchange: x + "-probe", Time: now},
			{ID: "e-" + turn, Kind: event.RunEnded, Session: "s", Turn: turn, Time: now},
		} {
			if _, _, err := st.Append(e); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.KeepCall(body.Call{Exchange: x, Session: "s", Vendor: "anthropic", Time: now, Size: 100 + i,
			Request: body.Request{Top: json.RawMessage(bigTop(i)), Pieces: []body.Piece{
				{Kind: body.System, Label: "text", JSON: json.RawMessage(`{"type":"text","text":"be good"}`)},
				{Kind: body.Message, Label: "user", JSON: json.RawMessage(`{"role":"user","content":"turn ` + turn + `"}`)}}}}); err != nil {
			t.Fatal(err)
		}
		if err := st.KeepReply(body.Reply{Exchange: x, Status: 200, Stop: "end_turn", Time: now,
			Message: json.RawMessage(`{"role":"assistant","content":"answer ` + turn + `"}`)}); err != nil {
			t.Fatal(err)
		}
		// Turn t1 has two events with a large field, kept beside them.
		for k, word := range []string{"some ", "other"} {
			if i != 1 {
				break
			}
			if _, stored, err := st.Append(event.Event{ID: fmt.Sprint("tool-", k), Kind: event.ToolCompleted, Session: "s", Turn: turn, ToolID: fmt.Sprint(k), Time: now,
				ToolOutput: strings.Repeat(word, 200)}); err != nil || !stored {
				t.Fatal(stored, err)
			}
		}
		now = now.Add(time.Second)
	}
	if _, _, err := st.Append(event.Event{ID: "plan-1", Kind: "plan.usage", Session: "s", Time: now,
		Data: json.RawMessage(`{"vendor":"anthropic","plan":{"window":"5h"}}`)}); err != nil {
		t.Fatal(err)
	}
	for {
		more, err := st.indexBatch(0, 0)
		if err != nil {
			t.Fatal(err)
		}
		if !more {
			break
		}
	}
	st.Close()

	// Pieces and a run no call names; an alias, whose kept piece waits.
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO call_runs(hash, held, size, bytes) VALUES(unhex(?), 0, 3, CAST('run' AS BLOB))`, fmt.Sprintf("%x", sha256.Sum256([]byte("run")))); err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		b := []byte(fmt.Sprintf(`{"manifest":%d,"pad":%q}`, i, strings.Repeat("m", 2000)))
		h := sha256.Sum256(b)
		if err := putPiece(db, newPiece{hash: fmt.Sprintf("%x", h), bytes: b}, 1); err != nil {
			t.Fatal(err)
		}
	}
	w := []byte(`{"waiting":true}`)
	wh := fmt.Sprintf("%x", sha256.Sum256(w))
	if _, err := db.Exec(`INSERT INTO sent_pieces(hash, bytes, size, created) VALUES(?, ?, ?, 1);
		INSERT INTO piece_aliases(sent, kept) VALUES('sent-hash', ?)`, wh, w, len(w), wh); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
}

func fileHash(t *testing.T, path string) [32]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func failed(rep VerifyReport) []string {
	var out []string
	for _, c := range rep.Checks {
		if !c.OK {
			out = append(out, c.Name+": "+c.Detail)
		}
	}
	return out
}

// Control's record: the pieces and the run nothing names, and the search
// index, are left out, the check passes, and the old file's bytes are
// as they were. The new file opens as a store and reads every call as the
// old one did; its feeder fills the index again.
func TestCompactControl(t *testing.T) {
	dir := t.TempDir()
	old, fresh := filepath.Join(dir, "events.db"), filepath.Join(dir, "events.new.db")
	buildRecord(t, old, 6)
	before := fileHash(t, old)
	res, err := Compact(old, fresh, nil)
	if err != nil {
		t.Fatal(err)
	}
	est, err := EstimateCompact(old)
	if err != nil {
		t.Fatal(err)
	}
	oldInfo, _ := os.Stat(old)
	newInfo, _ := os.Stat(fresh)
	if est.Bytes < newInfo.Size() || est.Bytes >= oldInfo.Size() {
		t.Fatalf("estimate %+v; want at least the new file's %d and under the old file's %d", est, newInfo.Size(), oldInfo.Size())
	}
	if res.PiecesBefore-res.PiecesAfter != 5 {
		t.Fatalf("pieces %d -> %d; want the 5 nothing names left out", res.PiecesBefore, res.PiecesAfter)
	}
	if strings.Join(res.LeftOut, ",") == "" || !strings.Contains(strings.Join(res.LeftOut, ","), "search_indexed") {
		t.Fatalf("left out %v; want the search index", res.LeftOut)
	}
	rep, err := VerifyCompact(old, fresh, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK() {
		t.Fatalf("the check failed: %v", failed(rep))
	}
	if fileHash(t, old) != before {
		t.Fatal("the old file changed")
	}

	st, err := Open(fresh)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	was, err := OpenReadOnly(old)
	if err != nil {
		t.Fatal(err)
	}
	defer was.Close()
	if o, n := count(t, was, `SELECT COUNT(*) FROM call_runs`), count(t, st, `SELECT COUNT(*) FROM call_runs`); o-n != 1 {
		t.Fatalf("runs %d -> %d; want the one no call names left out", o, n)
	}
	if b, ok, err := st.PieceBytes("sent-hash"); err != nil || !ok || string(b) != `{"waiting":true}` {
		t.Fatalf("the alias's waiting piece: %q %v %v", b, ok, err)
	}
	for {
		more, err := st.indexBatch(0, 0)
		if err != nil {
			t.Fatalf("the feeder on the new file: %v", err)
		}
		if !more {
			break
		}
	}
	var indexed int
	if err := st.r.QueryRow(`SELECT COUNT(*) FROM search_indexed`).Scan(&indexed); err != nil || indexed == 0 {
		t.Fatalf("the feeder indexed %d pieces, %v", indexed, err)
	}
	var latest int
	if err := st.r.QueryRow(`SELECT COUNT(*) FROM plan_latest`).Scan(&latest); err != nil || latest != 1 {
		t.Fatalf("plan_latest holds %d rows, %v", latest, err)
	}
}

// fakeConfirm confirms the turns it names.
type fakeConfirm map[string]bool

func (f fakeConfirm) Confirmed(session, turn string, h TurnHolding) (bool, string, error) {
	if f[turn] {
		return true, "", nil
	}
	return false, "not confirmed", nil
}

// A runner's record: the confirmed turns are left out, their events, calls,
// replies and probes, and no other; the check, which asks again, passes.
func TestCompactRunner(t *testing.T) {
	dir := t.TempDir()
	old, fresh := filepath.Join(dir, "events.db"), filepath.Join(dir, "events.new.db")
	buildRecord(t, old, 4)
	c := fakeConfirm{"t0": true, "t3": true}
	res, err := Compact(old, fresh, c)
	if err != nil {
		t.Fatal(err)
	}
	if res.Turns != 4 || res.Confirmed != 2 || res.Kept["not confirmed"] != 2 {
		t.Fatalf("turns %d, confirmed %d, kept %v", res.Turns, res.Confirmed, res.Kept)
	}
	if res.Removed != (CompactRemoved{Events: 10, Calls: 2, Replies: 2, CallTurns: 4}) {
		t.Fatalf("removed %+v", res.Removed)
	}
	rep, err := VerifyCompact(old, fresh, c)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK() || rep.Removed != res.Removed {
		t.Fatalf("the check: %v, removed %+v", failed(rep), rep.Removed)
	}
	st, err := OpenReadOnly(fresh)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	turns, err := st.RecordedTurns()
	if err != nil || len(turns) != 2 || turns[0].Turn != "t1" || turns[1].Turn != "t2" {
		t.Fatalf("the new file's turns: %v %v", turns, err)
	}
	if _, ok, _ := st.CallContext("x-t0", true); ok {
		t.Fatal("a confirmed turn's call is still kept")
	}
	if c, ok, err := st.CallContext("x-t1", true); err != nil || !ok || c.Reply == nil {
		t.Fatalf("a kept turn's call: %+v %v %v", c, ok, err)
	}
}

// The check catches each kind of difference: a changed event, a missing
// piece, a changed top, a removed turn no check confirmed, and a confirmed
// turn still there.
func TestVerifyCatchesEachMismatch(t *testing.T) {
	dir := t.TempDir()
	old, built := filepath.Join(dir, "events.db"), filepath.Join(dir, "built.db")
	buildRecord(t, old, 4)
	if _, err := Compact(old, built, nil); err != nil {
		t.Fatal(err)
	}
	runnerBuilt := filepath.Join(dir, "runner-built.db")
	if _, err := Compact(old, runnerBuilt, fakeConfirm{"t1": true}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, from, change string
		confirm            Confirmer
		want               string
	}{
		{name: "changed event", from: built, change: `UPDATE events SET data = replace(data, 't1', 'tX') WHERE seq = 7`, want: "events"},
		{name: "another event's fields beside", from: built, change: `UPDATE events SET beside = (SELECT MAX(beside) FROM events) WHERE beside = (SELECT MIN(beside) FROM events)`, want: "events"},
		{name: "deleted event", from: built, change: `DELETE FROM events WHERE seq = 3`, want: "events"},
		{name: "missing piece", from: built, change: `DELETE FROM pieces WHERE hash = (SELECT hash FROM replies LIMIT 1)`, want: "pieces"},
		{name: "changed piece", from: built, change: `UPDATE pieces SET bytes = CAST('{"x":1}' AS BLOB) WHERE hash = (SELECT hash FROM replies LIMIT 1)`, want: "pieces"},
		{name: "changed top", from: built, change: `UPDATE calls SET top = (SELECT top FROM calls WHERE exchange = 'x-t1') WHERE exchange = 'x-t0'`, want: "calls"},
		{name: "changed piece list", from: built, change: `UPDATE calls SET list = x'00' WHERE exchange = 'x-t2'`, want: "calls"},
		{name: "changed run", from: built, change: `UPDATE call_runs SET bytes = zeroblob(length(bytes)) WHERE hash = (SELECT substr(list, 2, 32) FROM calls WHERE exchange = 'x-t2')`, want: "pieces"},
		{name: "missing run", from: built, change: `DELETE FROM call_runs WHERE hash = (SELECT substr(list, 2, 32) FROM calls WHERE exchange = 'x-t2')`, want: "calls"},
		{name: "changed reply", from: built, change: `UPDATE replies SET stop = 'max_tokens' WHERE exchange = 'x-t2'`, want: "table replies"},
		{name: "changed meta", from: built, change: `UPDATE meta SET value = 'st_other' WHERE key = 'store'`, want: "table meta"},
		{name: "removed turn no check confirmed", from: runnerBuilt, confirm: fakeConfirm{}, want: "events"},
		{name: "confirmed turn still there", from: built, confirm: fakeConfirm{"t2": true}, want: "events"},
		{name: "a dropped index", from: built, change: `DROP INDEX events_kind`, want: "schema"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "events.new.db")
			copyFile(t, tc.from, p)
			if tc.change != "" {
				db, err := sql.Open("sqlite", "file:"+p)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(tc.change); err != nil {
					t.Fatal(err)
				}
				db.Close()
			}
			rep, err := VerifyCompact(old, p, tc.confirm)
			if err != nil {
				t.Fatal(err)
			}
			if rep.OK() {
				t.Fatal("the check passed")
			}
			found := false
			for _, c := range rep.Checks {
				if c.Name == tc.want && !c.OK {
					found = true
				}
			}
			if !found {
				t.Fatalf("want %s failed; failed: %v", tc.want, failed(rep))
			}
		})
	}
}

// A new file that is there already is not written over.
func TestCompactRefusesAFileThere(t *testing.T) {
	dir := t.TempDir()
	old, fresh := filepath.Join(dir, "events.db"), filepath.Join(dir, "events.new.db")
	buildRecord(t, old, 2)
	if _, err := Compact(old, fresh, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Compact(old, fresh, nil); err == nil {
		t.Fatal("a second build over the first passed")
	}
}

// An AUTOINCREMENT counter is copied, and a new file whose counter is lower
// than the old one's fails the check, though every row is the same.
func TestVerifyComparesAutoincrementCounters(t *testing.T) {
	dir := t.TempDir()
	old, fresh := filepath.Join(dir, "events.db"), filepath.Join(dir, "events.new.db")
	buildRecord(t, old, 2)
	db, err := sql.Open("sqlite", "file:"+old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE counted (id INTEGER PRIMARY KEY AUTOINCREMENT, v TEXT);
		INSERT INTO counted(v) VALUES('a'), ('b'), ('c'); DELETE FROM counted WHERE v = 'c';
		PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := Compact(old, fresh, nil); err != nil {
		t.Fatal(err)
	}
	if rep, err := VerifyCompact(old, fresh, nil); err != nil || !rep.OK() {
		t.Fatalf("the check: %v %v", failed(rep), err)
	}
	db, err = sql.Open("sqlite", "file:"+fresh)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE sqlite_sequence SET seq = 2 WHERE name = 'counted'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	rep, err := VerifyCompact(old, fresh, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.OK() || !strings.Contains(strings.Join(failed(rep), ";"), "table sqlite_sequence") {
		t.Fatalf("a lower counter passed: %v", failed(rep))
	}
}

// The pieces the new file keeps from the old are in the old file's order,
// which is time order: the search index bounds a session's read by its
// pieces' rowids (Fable t_81e02c24839ac039 P2: copied by the hash index,
// they came out in hash order).
func TestCompactKeepsPieceOrder(t *testing.T) {
	dir := t.TempDir()
	old, fresh := filepath.Join(dir, "events.db"), filepath.Join(dir, "events.new.db")
	buildRecord(t, old, 40)
	if _, err := Compact(old, fresh, nil); err != nil {
		t.Fatal(err)
	}
	order := func(p string) []string {
		db, err := openFrozen(p)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var out []string
		if err := eachRow(db, func(r *sql.Rows) error {
			var h string
			if err := r.Scan(&h); err != nil {
				return err
			}
			out = append(out, h)
			return nil
		}, `SELECT hash FROM pieces ORDER BY rowid`); err != nil {
			t.Fatal(err)
		}
		return out
	}
	kept := map[string]bool{}
	got := order(fresh)
	for _, h := range got {
		kept[h] = true
	}
	var want []string
	for _, h := range order(old) {
		if kept[h] {
			want = append(want, h)
		}
	}
	if len(want) < 40 || strings.Join(got[:len(want)], ",") != strings.Join(want, ",") {
		t.Fatalf("the new file's pieces are not in the old file's order (%d kept of the old)", len(want))
	}
}

// The piece copy sorts nothing: SQLite reads the old pieces in rowid order,
// so no kept piece is held in memory for an ORDER BY (Fable
// t_0a0827587f31c738 P2: by the hash index, every kept piece was sorted in
// memory).
func TestCopyPiecesSortsNothing(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "events.db")
	buildRecord(t, old, 2)
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "plan.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(callsSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ATTACH DATABASE ? AS old; CREATE TEMP TABLE named (hash TEXT PRIMARY KEY)`, "file:"+old+"?mode=ro"); err != nil {
		t.Fatal(err)
	}
	var plan []string
	if err := eachRow(db, func(r *sql.Rows) error {
		var id, parent, unused int
		var detail string
		if err := r.Scan(&id, &parent, &unused, &detail); err != nil {
			return err
		}
		plan = append(plan, detail)
		return nil
	}, `EXPLAIN QUERY PLAN `+copyPieces, 0, 1<<62); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(plan, " | ")
	// The table itself, in rowid order (a scan, or a range of rowids for a
	// chunk), and no sort.
	if strings.Contains(all, "TEMP B-TREE") || !(strings.Contains(all, "SCAN old.pieces") || strings.Contains(all, "SEARCH old.pieces USING INTEGER PRIMARY KEY")) {
		t.Fatalf("the piece copy's plan: %s", all)
	}
}

// A piece the old file names and lacks, or holds under a name its bytes do
// not hash to, is the old file's flaw: the copy keeps it the same, the check
// passes and lists it by owner and piece. A flaw the copy adds still fails.
func TestVerifyListsFlawsTheOldFileHas(t *testing.T) {
	dir := t.TempDir()
	old, fresh := filepath.Join(dir, "events.db"), filepath.Join(dir, "events.new.db")
	buildRecord(t, old, 4)
	msg := fmt.Sprintf("%x", sha256.Sum256([]byte(`{"role":"user","content":"turn t1"}`)))
	reply := fmt.Sprintf("%x", sha256.Sum256([]byte(`{"role":"assistant","content":"answer t2"}`)))
	db, err := sql.Open("sqlite", "file:"+old)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		sql string
		arg []any
	}{{`DELETE FROM pieces WHERE hash = ?`, []any{msg}},
		{`UPDATE pieces SET bytes = CAST('{"changed":1}' AS BLOB), size = 13 WHERE hash = ?`, []any{reply}},
		{`PRAGMA wal_checkpoint(TRUNCATE)`, nil}} {
		if _, err := db.Exec(q.sql, q.arg...); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	if _, err := Compact(old, fresh, nil); err != nil {
		t.Fatal(err)
	}
	rep, err := VerifyCompact(old, fresh, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK() {
		t.Fatalf("the check failed on the old file's own flaws: %v", failed(rep))
	}
	var got []string
	for _, f := range rep.OldFlaws {
		got = append(got, f.String())
	}
	all := strings.Join(got, "\n")
	if !strings.Contains(all, "call x-t1: piece "+msg+": missing") || !strings.Contains(all, "reply x-t2: piece "+reply+": its bytes hash to") {
		t.Fatalf("the flaws listed:\n%s", all)
	}
	// A flaw the copy adds: another piece missing in the new file only.
	other := fmt.Sprintf("%x", sha256.Sum256([]byte(`{"role":"user","content":"turn t3"}`)))
	db, err = sql.Open("sqlite", "file:"+fresh)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM pieces WHERE hash = ?`, other); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if rep, err = VerifyCompact(old, fresh, nil); err != nil || rep.OK() || !strings.Contains(strings.Join(failed(rep), ";"), "call x-t3: piece "+other+": missing") {
		t.Fatalf("a flaw the copy added: %v %v", failed(rep), err)
	}
}

// A runner's newest turns, confirmed and left out, take the highest seqs
// with them: the new file keeps the highest seq handed out, so the next
// event gets a seq never used, and the check fails a copy that lost it.
func TestCompactKeepsTheLastSeq(t *testing.T) {
	dir := t.TempDir()
	old, fresh := filepath.Join(dir, "events.db"), filepath.Join(dir, "events.new.db")
	buildRecord(t, old, 4)
	st, err := OpenReadOnly(old)
	if err != nil {
		t.Fatal(err)
	}
	var last int64
	if err := st.r.QueryRow(`SELECT MAX(seq) FROM events`).Scan(&last); err != nil {
		t.Fatal(err)
	}
	st.Close()
	// The plan reading, the newest event, is no turn's: drop it, so the
	// newest events are the newest turn's.
	db, err := sql.Open("sqlite", "file:"+old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM events WHERE seq = ?; PRAGMA wal_checkpoint(TRUNCATE)`, last); err != nil {
		t.Fatal(err)
	}
	db.Close()
	last--
	c := fakeConfirm{"t2": true, "t3": true}
	res, err := Compact(old, fresh, c)
	if err != nil {
		t.Fatal(err)
	}
	if res.SeqFloor != last {
		t.Fatalf("the floor kept: %d, want %d", res.SeqFloor, last)
	}
	if rep, err := VerifyCompact(old, fresh, c); err != nil || !rep.OK() {
		t.Fatalf("the check: %v %v", failed(rep), err)
	}
	broken := filepath.Join(dir, "broken.db")
	copyFile(t, fresh, broken)
	db, err = sql.Open("sqlite", "file:"+broken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM meta WHERE key = ?`, seqFloorKey); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if rep, err := VerifyCompact(old, broken, c); err != nil || rep.OK() || !strings.Contains(strings.Join(failed(rep), ";"), "last_seq") {
		t.Fatalf("a copy that lost the last seq: %v %v", failed(rep), err)
	}
	ns, err := Open(fresh)
	if err != nil {
		t.Fatal(err)
	}
	defer ns.Close()
	out, _, err := ns.Append(event.Event{ID: "next", Kind: event.RunEnded, Session: "s", Turn: "t9", Time: time.Now()})
	if err != nil || out.Seq != last+1 {
		t.Fatalf("the next event's seq: %d %v, want %d", out.Seq, err, last+1)
	}
}

// A new file that still holds the search index fails the check: its rows
// name the old file's piece rowids.
func TestVerifyFailsACopiedSearchIndex(t *testing.T) {
	dir := t.TempDir()
	old, fresh := filepath.Join(dir, "events.db"), filepath.Join(dir, "events.new.db")
	buildRecord(t, old, 2)
	if _, err := Compact(old, fresh, nil); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+fresh)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE search_indexed (piece INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	rep, err := VerifyCompact(old, fresh, nil)
	if err != nil || rep.OK() || !strings.Contains(strings.Join(failed(rep), ";"), "no search index") {
		t.Fatalf("a copy with a search index: %v %v", failed(rep), err)
	}
}

// largeTopsRecord builds, at path, a record of 8 calls whose tops hold 300
// values each, of the sizes given in turn, and answers how many values.
func largeTopsRecord(t *testing.T, path string, sizes ...int) int {
	t.Helper()
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	values := 0
	for c := range 8 {
		var els []string
		for v := range 300 {
			n := sizes[v%len(sizes)]
			fill := noise(c*300+v, n)
			els = append(els, fmt.Sprintf(`{"name":"t%d-%d","description":%q}`, c, v, fill))
			values++
		}
		top := `{"model":"m","tools":[` + strings.Join(els, ",") + `]}`
		if err := st.KeepCall(body.Call{Exchange: fmt.Sprintf("x-%d", c), Session: "s", Vendor: "anthropic", Time: time.Unix(0, 1), Size: len(top),
			Request: body.Request{Top: json.RawMessage(top)}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return values
}

// The estimate is a hint printed before a run, never a refusal: these log
// it against what Compact wrote, for values of several shapes, and fail
// only when the estimate cannot be made.
func TestEstimateHint(t *testing.T) {
	for _, sizes := range [][]int{{2100}, {1500, 2700}, {150, 3900}, {200, 300, 500}, {3980, 1400}} {
		dir := t.TempDir()
		old, fresh := filepath.Join(dir, "events.db"), filepath.Join(dir, "events.new.db")
		largeTopsRecord(t, old, sizes...)
		est, err := EstimateCompact(old)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Compact(old, fresh, nil); err != nil {
			t.Fatal(err)
		}
		fi, _ := os.Stat(fresh)
		t.Logf("values of %v bytes: written %d, hint %d (%.2f)", sizes, fi.Size(), est.Bytes, float64(est.Bytes)/float64(fi.Size()))
	}
}

// fakeDisk is a disk of capacity bytes whose only file is the one at path:
// a Room with floor on it, its free space what that file leaves. A file
// takes the blocks it holds, as a real disk counts it, not its length: a
// hole SQLite left below the end takes nothing until it is written.
func fakeDisk(t *testing.T, path string, capacity, floor int64) *Room {
	size := func() (int64, error) {
		fi, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			return min(st.Blocks*512, fi.Size()), nil
		}
		return fi.Size(), nil
	}
	return &Room{Floor: floor, Size: size, Free: func() (int64, error) {
		n, err := size()
		return capacity - n, err
	}}
}

// A disk that runs out partway: Compact stops at the floor, with ErrFloor,
// and the new file never took the disk under it; the old file is as it was.
// With room to spare, the same record compacts and checks.
func TestCompactStopsAtTheFloor(t *testing.T) {
	dir := t.TempDir()
	old, fresh := filepath.Join(dir, "events.db"), filepath.Join(dir, "events.new.db")
	largeTopsRecord(t, old, 2100)
	before := fileHash(t, old)
	const floor = 64 << 20
	capacity := int64(floor + 3<<20) // 3 MB above the floor; the copy takes about 10
	_, err := CompactIn(old, fresh, nil, fakeDisk(t, fresh, capacity, floor))
	if !errors.Is(err, ErrFloor) {
		t.Fatalf("a disk that runs out: %v, want ErrFloor", err)
	}
	fi, err := os.Stat(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if capacity-fi.Size() < floor {
		t.Fatalf("the new file took the disk to %d free, under the floor %d", capacity-fi.Size(), floor)
	}
	if fileHash(t, old) != before {
		t.Fatal("a stopped compact changed the old file")
	}
	// Under the floor from the start: stopped before any page is written.
	other := filepath.Join(dir, "other.db")
	if _, err := CompactIn(old, other, nil, &Room{Free: func() (int64, error) { return floor - 1, nil }, Size: func() (int64, error) { return 0, nil }, Floor: floor}); !errors.Is(err, ErrFloor) {
		t.Fatalf("a disk under the floor: %v, want ErrFloor", err)
	}
	if fi, err := os.Stat(other); err == nil && fi.Size() > 0 {
		t.Fatalf("a compact under the floor wrote %d bytes", fi.Size())
	}
	// The floor through every phase of the copy: whatever room it has, it
	// stops at the floor or finishes, and never takes the disk under it.
	for room := int64(0); room <= 12<<20; room += 256 << 10 {
		p := filepath.Join(dir, fmt.Sprintf("sweep-%d.db", room))
		disk := fakeDisk(t, p, floor+room, floor)
		_, err := CompactIn(old, p, nil, disk)
		if err != nil && !errors.Is(err, ErrFloor) {
			t.Fatalf("room %d: %v", room, err)
		}
		used, serr := disk.Size()
		if serr != nil {
			t.Fatal(serr)
		}
		if used > room {
			t.Fatalf("room %d: the new file took %d bytes, under the floor by %d", room, used, used-room)
		}
		if fi, serr := os.Stat(p); serr == nil && fi.Size() > room {
			t.Fatalf("room %d: the new file is %d bytes long, past the room by %d", room, fi.Size(), fi.Size()-room)
		}
		os.Remove(p)
	}
	// Room to spare: done, and the check passes.
	roomy := filepath.Join(dir, "roomy.db")
	if _, err := CompactIn(old, roomy, nil, fakeDisk(t, roomy, floor+1<<30, floor)); err != nil {
		t.Fatal(err)
	}
	if rep, err := VerifyCompact(old, roomy, nil); err != nil || !rep.OK() {
		t.Fatalf("the check: %v %v", failed(rep), err)
	}
}

// The rewrite reads every turn's events and claims in one pass; what it
// finds of each turn is what the live trim's per-turn reads find: the same
// holding (HoldingOf), and the same events and calls RemoveTurn removes,
// probes and claimed calls no event names included.
func TestConfirmedTurnsMatchesPerTurnReads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.db")
	buildRecord(t, path, 6)
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.w.Exec(`INSERT INTO call_turns(exchange, session, turn) VALUES ('x-claimed-only', 's', 't2')`); err != nil {
		t.Fatal(err)
	}
	st.Close()
	db, err := openFrozen(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	all := fakeConfirm{}
	holdings := map[string]TurnHolding{}
	for i := range 6 {
		all[fmt.Sprintf("t%d", i)] = true
	}
	seqs, xs, _, n, _, err := confirmedTurns(db, recordingConfirm{all, holdings})
	if err != nil || n != 6 {
		t.Fatalf("confirmed %d: %v", n, err)
	}
	fs := frozenStore(db)
	wantSeqs, wantXs := map[int64]bool{}, map[string]bool{}
	for i := range 6 {
		turn := fmt.Sprintf("t%d", i)
		h, err := fs.HoldingOf("s", turn)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(sortedHolding(h), sortedHolding(holdings[turn])) {
			t.Fatalf("turn %s: one pass %+v, per turn %+v", turn, holdings[turn], h)
		}
		if err := eachRow(db, func(r *sql.Rows) error {
			var s int64
			if err := r.Scan(&s); err != nil {
				return err
			}
			wantSeqs[s] = true
			return nil
		}, `SELECT seq FROM events WHERE `+turnEvents, "s", turn); err != nil {
			t.Fatal(err)
		}
		if err := eachRow(db, func(r *sql.Rows) error {
			var x string
			if err := r.Scan(&x); err != nil {
				return err
			}
			wantXs[x] = true
			return nil
		}, removingExchanges("main"), "s", turn); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(seqs, wantSeqs) || !reflect.DeepEqual(xs, wantXs) {
		t.Fatalf("one pass: seqs %v exchanges %v; per turn: %v %v", seqs, xs, wantSeqs, wantXs)
	}
	if !xs["x-claimed-only"] || !xs["x-t1-probe"] {
		t.Fatalf("a claimed call or a probe's call is missing: %v", xs)
	}
}

// recordingConfirm confirms as c does and keeps each holding it was asked
// about.
type recordingConfirm struct {
	c    fakeConfirm
	seen map[string]TurnHolding
}

func (r recordingConfirm) Confirmed(session, turn string, h TurnHolding) (bool, string, error) {
	r.seen[turn] = h
	return r.c.Confirmed(session, turn, h)
}

// sortedHolding is h with its lists in one order, as map order sets them.
func sortedHolding(h TurnHolding) TurnHolding {
	slices.Sort(h.Calls)
	slices.Sort(h.Replies)
	return h
}

// A call that only a session.status_changed event of the turn names is in
// no holding (HoldingOf passes over that kind), yet RemoveTurn would remove
// it: the live trim refuses such a turn (ErrTurnGrew), so the rewrite keeps
// it, its events and the call, and the check agrees.
func TestCompactRunnerKeepsWhereTheTrimRefuses(t *testing.T) {
	dir := t.TempDir()
	old, fresh := filepath.Join(dir, "events.db"), filepath.Join(dir, "events.new.db")
	buildRecord(t, old, 2)
	st, err := Open(old)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_765_000_100, 0).UTC()
	if _, _, err := st.Append(event.Event{ID: "sc-t0", Kind: "session.status_changed", Session: "s", Turn: "t0", Exchange: "x-status", Time: now}); err != nil {
		t.Fatal(err)
	}
	if err := st.KeepCall(body.Call{Exchange: "x-status", Session: "s", Vendor: "anthropic", Time: now, Size: 10,
		Request: body.Request{Top: json.RawMessage(`{"model":"m"}`)}}); err != nil {
		t.Fatal(err)
	}
	// The live trim, on a copy, refuses the turn.
	live := filepath.Join(dir, "live.db")
	st.Close()
	b, err := os.ReadFile(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(live, b, 0o600); err != nil {
		t.Fatal(err)
	}
	lst, err := Open(live)
	if err != nil {
		t.Fatal(err)
	}
	h, err := lst.HoldingOf("s", "t0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lst.RemoveTurn("s", "t0", h); !errors.Is(err, ErrTurnGrew) {
		t.Fatalf("the live trim: %v, want ErrTurnGrew", err)
	}
	lst.Close()

	c := fakeConfirm{"t0": true, "t1": true}
	res, err := Compact(old, fresh, c)
	if err != nil {
		t.Fatal(err)
	}
	if res.Confirmed != 1 || len(res.Kept) == 0 {
		t.Fatalf("confirmed %d, kept %v: the turn the trim refuses must be kept", res.Confirmed, res.Kept)
	}
	rep, err := VerifyCompact(old, fresh, c)
	if err != nil || !rep.OK() {
		t.Fatalf("the check: %v %v", failed(rep), err)
	}
	nst, err := OpenReadOnly(fresh)
	if err != nil {
		t.Fatal(err)
	}
	defer nst.Close()
	if _, ok, err := nst.CallContext("x-status", true); err != nil || !ok {
		t.Fatalf("the call only a status event names is gone: %v %v", ok, err)
	}
	if _, ok, _ := nst.CallContext("x-t0", true); !ok {
		t.Fatal("the refused turn's own call is gone")
	}
	if _, ok, _ := nst.CallContext("x-t1", true); ok {
		t.Fatal("a turn the trim would remove is still kept")
	}
}
