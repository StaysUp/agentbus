package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/store"
)

// v078 puts a record 0.7.8 wrote (testdata), control's or its runner's, in a
// folder of its own, and answers the folder.
func v078(t *testing.T, name string) string {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "v078.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if err != nil {
			t.Fatal(name, err)
		}
		if h.Name != name+".db" {
			continue
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "events.db"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
}

func change(t *testing.T, path string, stmts ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, s := range append(stmts, `PRAGMA wal_checkpoint(TRUNCATE)`) {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(s, err)
		}
	}
}

func fileOf(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func newUpgrade(out io.Writer) *upgrade {
	return &upgrade{out: out, free: func(string) (int64, error) { return 1 << 40, nil }, now: time.Now}
}

// asOld is what the record at path held, read with plain SQL in the older shape:
// each event's JSON, each call's whole top and pieces, each piece and reply.
func asOld(t *testing.T, path string) map[string]string {
	t.Helper()
	db, err := openFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	out, pieces := map[string]string{}, map[string][]byte{}
	read := func(row func(*sql.Rows) error, q string) {
		t.Helper()
		if err := each(db, row, q); err != nil {
			t.Fatal(q, err)
		}
	}
	read(func(r *sql.Rows) error {
		var seq int64
		var data string
		err := r.Scan(&seq, &data)
		out[fmt.Sprint("event ", seq)] = data
		return err
	}, `SELECT seq, data FROM events`)
	read(func(r *sql.Rows) error {
		var h string
		var b []byte
		err := r.Scan(&h, &b)
		pieces[h], out["piece "+h] = b, string(b)
		return err
	}, `SELECT hash, bytes FROM pieces`)
	read(func(r *sql.Rows) error {
		var c callRow
		if err := c.scan(r); err != nil {
			return err
		}
		top := []byte(c.top)
		if c.topPieces != nil {
			refs, err := oldTop(c.topPieces)
			if err != nil {
				return err
			}
			var at []int
			var ps [][]byte
			for _, e := range refs {
				at, ps = append(at, e.At), append(ps, pieces[e.Hash])
			}
			if top, err = body.JoinTop(top, at, ps); err != nil {
				return err
			}
		}
		all := string(top)
		var list []oldPiece
		if err := json.Unmarshal([]byte(c.pieces), &list); err != nil {
			return err
		}
		for _, p := range list {
			all += "\n" + p.Kind + " " + p.Label + " " + string(pieces[p.Hash])
		}
		out["call "+c.exchange] = all
		return nil
	}, oldCalls)
	return out
}

// asNew is the same, read through the store.
func asNew(t *testing.T, path string, like map[string]string) map[string]string {
	t.Helper()
	s, err := store.OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	out := map[string]string{}
	recs, err := s.After(0, store.Filter{}, 1_000_000)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		out[fmt.Sprint("event ", r.Seq)] = string(r.Data)
	}
	for k := range like {
		if h, ok := strings.CutPrefix(k, "piece "); ok {
			b, found, err := s.PieceBytes(h)
			if err != nil || !found {
				t.Fatal(k, found, err)
			}
			out[k] = string(b)
		}
		if x, ok := strings.CutPrefix(k, "call "); ok {
			c, found, err := s.CallContext(x, true)
			if err != nil || !found {
				t.Fatal(k, found, err)
			}
			all := string(c.Request)
			for _, p := range c.Pieces {
				all += "\n" + p.Kind + " " + p.Label + " " + string(p.JSON)
			}
			out[k] = all
		}
	}
	return out
}

func same(t *testing.T, got, want map[string]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%d things read, want %d", len(got), len(want))
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s reads\n%.300s\nwant\n%.300s", k, got[k], w)
		}
	}
}

// A control's record and a runner's, with a turn control has not got yet, read
// back byte for byte; each is smaller; the old file stays as it was, under a name
// that says what it is; and a second run changes nothing.
func TestUpgradesWhatV078Wrote(t *testing.T) {
	control, runner := v078(t, "control"), t.TempDir()
	if err := os.Rename(v078(t, "runner"), filepath.Join(runner, "state")); err != nil {
		t.Fatal(err)
	}
	paths := []string{filepath.Join(control, "events.db"), filepath.Join(runner, "state", "events.db")}
	var was []string
	var want []map[string]string
	for _, p := range paths {
		was, want = append(was, fileOf(t, p)), append(want, asOld(t, p))
	}
	var out bytes.Buffer
	if err := newUpgrade(&out).run([]string{control, runner}); err != nil {
		t.Fatal(err)
	}
	for i, p := range paths {
		if fileOf(t, keptOf(p)) != was[i] {
			t.Errorf("%s changed", keptOf(p))
		}
		if now := fileOf(t, p); len(now) >= len(was[i]) {
			t.Errorf("%s is %d bytes, and was %d", p, len(now), len(was[i]))
		}
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v, want it readable by its owner only", p, fi.Mode(), err)
		}
		same(t, asNew(t, p, want[i]), want[i])
	}
	if !strings.Contains(out.String(), "the table folder_grants") || !strings.Contains(out.String(), keptOf(paths[0])) || !strings.Contains(out.String(), "The record was 1.1 MB and is") {
		t.Errorf("it said:\n%s", &out)
	}
	now := fileOf(t, paths[0])
	out.Reset()
	if err := newUpgrade(&out).run([]string{control}); err != nil || !strings.Contains(out.String(), "is upgraded already") || fileOf(t, paths[0]) != now {
		t.Errorf("a second run: %v\n%s", err, &out)
	}
	// The service opens it, and gives no seq again.
	s, err := store.Open(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Last() != 201 {
		t.Errorf("the last seq is %d, want 201", s.Last())
	}
}

// What an earlier release left comes along: a table with its indexes, a column of
// a table that is copied, one of each table with a new shape. An index on a column
// that is no more is named, and so is a table that is no table of rows.
func TestCarriesWhatAnEarlierReleaseLeft(t *testing.T) {
	dir := v078(t, "control")
	path := filepath.Join(dir, "events.db")
	change(t, path,
		`CREATE TABLE "old ""asks" (id TEXT PRIMARY KEY, n, b BLOB) WITHOUT ROWID; INSERT INTO "old ""asks" VALUES('a', 1.5, x'00ff'), ('b', NULL, 'text')`,
		`CREATE INDEX old_asks_n ON "old ""asks"(n)`,
		`ALTER TABLE replies ADD COLUMN settled INTEGER NOT NULL DEFAULT 7; UPDATE replies SET settled = rowid`,
		`ALTER TABLE events ADD COLUMN note TEXT; UPDATE events SET note = 'n' || seq WHERE seq % 2`,
		`ALTER TABLE calls ADD COLUMN "status cursor" INTEGER NOT NULL DEFAULT 3; UPDATE calls SET "status cursor" = rowid * 2 WHERE rowid > 1`,
		`ALTER TABLE pieces ADD COLUMN seen; UPDATE pieces SET seen = x'01' WHERE rowid = 5; UPDATE pieces SET seen = '01' WHERE rowid = 6`,
		`CREATE INDEX events_note ON events(note)`,
		`CREATE INDEX calls_pieces ON calls(pieces)`,
		`CREATE VIRTUAL TABLE old_words USING fts5(words)`,
	)
	const left = `SELECT group_concat(v, '|') FROM (SELECT quote(id) || quote(n) || quote(b) AS v FROM "old ""asks" UNION ALL SELECT exchange || quote(settled) FROM replies
		UNION ALL SELECT seq || quote(note) FROM events UNION ALL SELECT exchange || quote("status cursor") FROM calls UNION ALL SELECT hash || quote(seen) FROM pieces WHERE seen IS NOT NULL ORDER BY v)`
	one := func(q string) (v string) {
		t.Helper()
		db, err := openFile(path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.QueryRow(q).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	want, values := asOld(t, path), one(left)
	var out bytes.Buffer
	if err := newUpgrade(&out).run([]string{dir}); err != nil {
		t.Fatal(err)
	}
	if got := one(left); got != values {
		is, was := strings.Split(got, "|"), strings.Split(values, "|")
		for i := range min(len(is), len(was)) {
			if is[i] != was[i] {
				t.Fatalf("of what was left, %d values of %d, number %d reads %.200s, want %.200s", len(is), len(was), i, is[i], was[i])
			}
		}
		t.Errorf("%d values left, want %d", len(is), len(was))
	}
	if n := one(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('old_asks_n', 'events_note', 'calls_pieces', 'old_words')`); n != "2" {
		t.Errorf("%s of the indexes are there, want the two that can be", n)
	}
	for _, say := range []string{`the table old "asks`, "the column note of events", "the column status cursor of calls", "the column seen of pieces", "the index calls_pieces (", "the table old_words ("} {
		if !strings.Contains(out.String(), say) {
			t.Errorf("it does not name %q:\n%s", say, &out)
		}
	}
	same(t, asNew(t, path, want), want)
	// 0.8.0 writes to it as to any other.
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.KeepCall(body.Call{Exchange: "after", Session: "s", Vendor: "v", Time: time.Unix(1, 0), Request: body.Request{Top: json.RawMessage(`{"a":1}`)}}); err != nil {
		t.Error(err)
	}
}

// What a stop left in the write-ahead log is part of the record.
func TestTakesTheWriteAheadLog(t *testing.T) {
	dir := v078(t, "control")
	path := filepath.Join(dir, "events.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA journal_mode = WAL; PRAGMA wal_autocheckpoint = 0; INSERT INTO events SELECT seq + 1000, session, turn, 'x.test', time, client, data FROM events WHERE seq = 201`); err != nil {
		t.Fatal(err)
	}
	// The files as a stop of the machine leaves them.
	stopped := t.TempDir()
	for _, f := range []string{"events.db", "events.db-wal"} {
		if err := os.WriteFile(filepath.Join(stopped, f), []byte(fileOf(t, filepath.Join(dir, f))), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := newUpgrade(io.Discard).run([]string{stopped}); err != nil {
		t.Fatal(err)
	}
	s, err := store.OpenReadOnly(filepath.Join(stopped, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if recs, err := s.After(201, store.Filter{}, 10); err != nil || len(recs) != 1 || recs[0].Seq != 1201 {
		t.Errorf("the event in the log: %v %v", recs, err)
	}
}

// The check fails for each thing that could differ, and then the old record is in
// place and the new one is gone.
func TestTheCheckCatchesEachDifference(t *testing.T) {
	hash := func(b string) string { h := sha256.Sum256([]byte(b)); return hex.EncodeToString(h[:]) }
	for name, tc := range map[string]struct{ change, want string }{
		"an event's JSON":            {`UPDATE events SET data = replace(data, 'turn two', 'turn 2') WHERE seq = (SELECT MIN(seq) FROM events WHERE data LIKE '%turn two%')`, "event"},
		"an event's beside":          {`UPDATE events SET beside = (SELECT MAX(beside) FROM events) WHERE seq = (SELECT MIN(seq) FROM events WHERE beside IS NOT NULL)`, "event"},
		"an event's time":            {`UPDATE events SET time = time + 1 WHERE seq = 9`, "event 9"},
		"an event gone":              {`DELETE FROM events WHERE seq = 201`, "as many events"},
		"an event more":              {`INSERT INTO events SELECT 999, session, turn, 'x', time, client, data, beside FROM events WHERE seq = 201`, "as many events"},
		"a piece's bytes":            {`UPDATE pieces SET bytes = (SELECT bytes FROM pieces WHERE rowid = 1), held = (SELECT held FROM pieces WHERE rowid = 1), size = (SELECT size FROM pieces WHERE rowid = 1) WHERE rowid = 2`, "piece"},
		"a piece's age":              {`UPDATE pieces SET created = 1 WHERE rowid = 2`, "piece"},
		"a piece gone":               {`DELETE FROM pieces WHERE rowid = 2`, "piece"},
		"a piece more":               {`INSERT INTO pieces VALUES('` + hash("{}") + `', 0, 2, CAST('{}' AS BLOB), 1)`, "neither the old one nor a call"},
		"a piece of other bytes":     {`INSERT INTO pieces VALUES('` + hash("{}") + `', 0, 2, CAST('[]' AS BLOB), 1)`, "its hash names"},
		"a call's list":              {`UPDATE calls SET list = (SELECT list FROM calls WHERE exchange = 'x_h05') WHERE exchange = 'x_h06'`, "list of pieces"},
		"a call's top":               {`UPDATE calls SET top_list = (SELECT top_list FROM calls WHERE exchange = 'x_h05'), top = (SELECT top FROM calls WHERE exchange = 'x_h05') WHERE exchange = 'x_h06'`, "its top"},
		"a call's top, once whole":   {`UPDATE calls SET top = (SELECT top FROM calls WHERE exchange = 'x_h01'), top_list = (SELECT top_list FROM calls WHERE exchange = 'x_h01') WHERE exchange = 'x_h00'`, "its top"},
		"a call's size":              {`UPDATE calls SET size = 1 WHERE exchange = 'x_h06'`, "its fields"},
		"a call gone":                {`DELETE FROM calls WHERE exchange = 'x_h11'`, "as many calls"},
		"a run gone":                 {`DELETE FROM call_runs WHERE hash = (SELECT top FROM calls WHERE exchange = 'x_h06')`, "call"},
		"a run more":                 {`INSERT INTO call_runs VALUES(zeroblob(32), 0, 0, x'')`, "no call names"},
		"a reply":                    {`UPDATE replies SET stop = 'max_tokens' WHERE exchange = 'x_h06'`, "reply of call x_h06"},
		"a cursor":                   {`UPDATE consumer_cursors SET seq = 6 WHERE consumer = 'a-consumer'`, "consumer_cursors"},
		"the store's id":             {`UPDATE meta SET value = 'st_x' WHERE key = 'store'`, "meta"},
		"the search index's mark":    {`INSERT INTO meta VALUES('search_index', '1')`, "meta"},
		"a waiting piece":            {`DELETE FROM sent_pieces`, "sent_pieces"},
		"a leftover table's row":     {`DELETE FROM folder_grants WHERE id = 1`, "folder_grants"},
		"a leftover column's value":  {`UPDATE replies SET settled = 0 WHERE rowid = 3`, "replies"},
		"a leftover column of calls": {`UPDATE calls SET was = NULL WHERE rowid = 3`, "the column was of calls"},
		"a counter":                  {`UPDATE sqlite_sequence SET seq = 1`, "sqlite_sequence"},
		"an index gone":              {`DROP INDEX events_kind`, "tables and indexes"},
		"the shape":                  {`PRAGMA user_version = 0`, "before agentbus 0.8.0"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := v078(t, "control")
			path := filepath.Join(dir, "events.db")
			change(t, path, `ALTER TABLE replies ADD COLUMN settled INTEGER; UPDATE replies SET settled = 5`, `ALTER TABLE calls ADD COLUMN was INTEGER; UPDATE calls SET was = rowid`)
			before := fileOf(t, path)
			u := newUpgrade(io.Discard)
			u.at = func(step string) error {
				if step == "check" {
					change(t, partOf(path), tc.change)
				}
				return nil
			}
			err := u.run([]string{dir})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the check says %v, want %q", err, tc.want)
			}
			asItWas(t, dir, before)
		})
	}
}

// asItWas fails unless dir holds the record as it was, and no part of a new one.
func asItWas(t *testing.T, dir, before string) {
	t.Helper()
	path := filepath.Join(dir, "events.db")
	if fileOf(t, path) != before {
		t.Error("the record changed")
	}
	for _, p := range []string{partOf(path), keptOf(path)} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is there: %v", p, err)
		}
	}
}

// Stopped at any step, the record is whole under its name, and the next run goes
// from the start to the end.
func TestStopsAndStartsAgain(t *testing.T) {
	var steps []string
	u := newUpgrade(io.Discard)
	u.at = func(step string) error { steps = append(steps, step); return nil }
	if err := u.run([]string{v078(t, "control")}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"write", "indexes", "check", "link", "rename"} {
		if !slices.Contains(steps, s) {
			t.Fatalf("no step %q in %v", s, steps)
		}
	}
	for i, step := range steps {
		dir := v078(t, "control")
		path := filepath.Join(dir, "events.db")
		before := fileOf(t, path)
		n := 0
		u := newUpgrade(io.Discard)
		u.stop = func() bool { n++; return n == i+1 }
		if err := u.run([]string{dir}); !errors.Is(err, errStopped) {
			t.Fatalf("stopped at %s: %v", step, err)
		}
		if fileOf(t, path) != before {
			t.Fatalf("stopped at %s, the record changed", step)
		}
		// A stop of the machine leaves a part, whole or not.
		if err := os.WriteFile(partOf(path), []byte("part of a record"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := newUpgrade(io.Discard).run([]string{dir}); err != nil {
			t.Fatalf("again after a stop at %s: %v", step, err)
		}
		if store.CheckShape(path) != nil || fileOf(t, keptOf(path)) != before {
			t.Fatalf("again after a stop at %s: the new record is not in place beside the old one", step)
		}
	}
}

// Each refusal says why, and changes nothing.
func TestRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, dir, path string, u *upgrade)
		want    string
	}{
		"agentbus runs": {func(t *testing.T, dir, path string, u *upgrade) {
			f, err := os.OpenFile(path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { f.Close() })
			if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
				t.Fatal(err)
			}
		}, "agentbus is running on"},
		"no room": {func(t *testing.T, dir, path string, u *upgrade) {
			u.free = func(string) (int64, error) { return floor, nil }
		}, "Free some room"},
		"a later release's": {func(t *testing.T, dir, path string, u *upgrade) { change(t, path, `PRAGMA user_version = 99`) }, "such as a later one"},
		"an older one": {func(t *testing.T, dir, path string, u *upgrade) {
			change(t, path, `ALTER TABLE calls DROP COLUMN top_pieces`)
		}, "start 0.7.8 on it once"},
		"one with no table for waiting pieces": {func(t *testing.T, dir, path string, u *upgrade) { change(t, path, `DROP TABLE sent_pieces`) }, "start 0.7.8 on it once"},
		"a list of pieces it cannot read": {func(t *testing.T, dir, path string, u *upgrade) {
			change(t, path, `UPDATE calls SET pieces = '[{"h":"x"' WHERE exchange = 'x_h03'`)
		}, "call x_h03: its list of pieces cannot be read"},
		"a list with more in it": {func(t *testing.T, dir, path string, u *upgrade) {
			change(t, path, `UPDATE calls SET pieces = replace(pieces, '"k":', '"z":1,"k":') WHERE exchange = 'x_h03'`)
		}, "not as agentbus writes one"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := v078(t, "control")
			path := filepath.Join(dir, "events.db")
			u := newUpgrade(io.Discard)
			tc.prepare(t, dir, path, u)
			before := fileOf(t, path)
			if err := u.run([]string{dir}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%v, want %q", err, tc.want)
			}
			asItWas(t, dir, before)
		})
	}
	if err := newUpgrade(io.Discard).run([]string{t.TempDir()}); err == nil || !strings.Contains(err.Error(), "holds no record") {
		t.Errorf("a folder with no record: %v", err)
	}
	// A file under the name the old record gets is somebody's: it stays.
	dir := v078(t, "control")
	kept := keptOf(filepath.Join(dir, "events.db"))
	if err := os.WriteFile(kept, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := newUpgrade(io.Discard).run([]string{dir}); err == nil || !strings.Contains(err.Error(), "is there already") || fileOf(t, kept) != "mine" {
		t.Errorf("a file under the old record's name: %v", err)
	}
}

// The disk is looked at while the record is written, too.
func TestStopsWhenTheDiskFills(t *testing.T) {
	dir := v078(t, "control")
	path := filepath.Join(dir, "events.db")
	change(t, path, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 5000)
		INSERT INTO events SELECT 1000 + i, 's_many', '', 'x.many', i, '', json_object('id', 'm' || i, 'kind', 'x.many', 'session', 's_many') FROM n`)
	before := fileOf(t, path)
	looks := 0
	u := newUpgrade(io.Discard)
	u.free = func(string) (int64, error) {
		if looks++; looks > 2 {
			return floor - 1, nil
		}
		return 1 << 40, nil
	}
	if err := u.run([]string{dir}); err == nil || !strings.Contains(err.Error(), "less than this leaves alone") {
		t.Errorf("%v, want it to stop for the disk", err)
	}
	asItWas(t, dir, before)
}
