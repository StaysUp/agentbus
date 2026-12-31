package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	_ "modernc.org/sqlite"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/store"
)

// The search index is not copied: it names pieces by their rows, and agentbus
// makes it again. These rows of meta say how far it is.
const indexMarks = `'search_index', 'search_places'`

// oldColumns are the columns 0.7.8 has in the tables that have a new shape. Every
// other table has the shape it had.
var oldColumns = map[string][]string{
	"events": {"seq", "session", "turn", "kind", "time", "client", "data"},
	"calls":  {"exchange", "session", "vendor", "time", "size", "top", "pieces", "top_pieces"},
	"pieces": {"hash", "bytes", "size", "created"},
}

// openFile opens the record at path, which nothing writes: no lock, no file
// beside it.
func openFile(path string) (*sql.DB, error) {
	return sql.Open("sqlite", uri(path, "mode=ro", "immutable=1", "_pragma=query_only(1)"))
}

func uri(path string, params ...string) string {
	u := url.URL{Scheme: "file", Path: path}
	for i, p := range params {
		if i > 0 {
			u.RawQuery += "&"
		}
		u.RawQuery += p
	}
	return u.String()
}

type querier interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func each(q querier, read func(*sql.Rows) error, query string, args ...any) error {
	rows, err := q.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := read(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// plan is what the new record is made of.
type plan struct {
	objects []store.SchemaObject
	copied  []copied
	// extra are the columns an earlier release left in events, calls and pieces.
	extra []extra
	// left are what cannot come along, each with why.
	left    []string
	counter bool // the old record has counters (sqlite_sequence) to keep
}

// copied is a table that comes along as it is, with its own columns.
type copied struct{ table, columns string }

// extra is a column 0.8.0 does not know, of a table with a new shape.
type extra struct{ table, column, kind string }

// rowKey is what names a row of each table with a new shape.
var rowKey = map[string]string{"events": "seq", "calls": "exchange", "pieces": "hash"}

func quote(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

// planOf reads the old record's tables. One that lacks what 0.7.8 has is refused.
// What it has besides, which an earlier release left, comes along: a table as it
// is, a column with its values. What cannot is named in left.
func planOf(old *sql.DB) (plan, error) {
	var p plan
	fresh, err := store.RecordSchema()
	if err != nil {
		return p, err
	}
	had, err := store.SchemaOf(old, "main")
	if err != nil {
		return p, err
	}
	// The new record's objects are made once here, empty, so one that cannot be
	// made is known before anything is written.
	trial, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return p, err
	}
	defer trial.Close()
	trial.SetMaxOpenConns(1)
	add := func(o store.SchemaObject) error {
		_, err := trial.Exec(o.SQL)
		return err
	}
	// Tables that are not of rows alone: a virtual table, and those it is kept in.
	special := map[string]bool{}
	if err := each(old, func(r *sql.Rows) error {
		var name string
		err := r.Scan(&name)
		special[name] = true
		return err
	}, `SELECT name FROM pragma_table_list WHERE schema = 'main' AND type IN ('virtual', 'shadow')`); err != nil {
		return p, err
	}
	known, tables := map[string]bool{}, map[string]bool{}
	for _, o := range had {
		if o.Kind == "table" {
			tables[o.Name] = true
		}
	}
	older := errors.New("this record is from before agentbus 0.7.8: start 0.7.8 on it once, stop it, then run this again. Nothing was changed")
	for _, o := range fresh {
		known[o.Name] = true
		want, changed := oldColumns[o.Name]
		if o.Kind != "table" || o.Name == "call_runs" {
			continue
		}
		if !tables[o.Name] {
			return p, older
		}
		if !changed {
			continue
		}
		if err := add(o); err != nil {
			return p, err
		}
		got := map[string]string{}
		var names []string
		if err := each(old, func(r *sql.Rows) error {
			var name, kind string
			err := r.Scan(&name, &kind)
			got[name] = kind
			names = append(names, name)
			return err
		}, `SELECT name, type FROM pragma_table_info(?) ORDER BY cid`, o.Name); err != nil {
			return p, err
		}
		for _, c := range want {
			if _, ok := got[c]; !ok {
				return p, older
			}
		}
		for _, c := range names {
			if slices.Contains(want, c) {
				continue
			}
			// Its values and its type, and no rule: 0.8.0 writes rows without it.
			if _, err := trial.Exec(`ALTER TABLE ` + quote(o.Name) + ` ADD COLUMN ` + quote(c) + ` ` + got[c]); err != nil {
				p.left = append(p.left, fmt.Sprintf("the column %s of %s (0.8.0 has another by that name)", c, o.Name))
				continue
			}
			p.extra = append(p.extra, extra{o.Name, c, got[c]})
		}
	}
	for _, o := range fresh {
		if o.Name == "call_runs" {
			if err := add(o); err != nil {
				return p, err
			}
		}
	}
	for _, o := range had {
		if _, changed := oldColumns[o.Name]; o.Kind != "table" || changed {
			continue
		}
		if special[o.Name] {
			p.left = append(p.left, "the table "+o.Name+" (a search index of another program's)")
			continue
		}
		if o.Name == "call_runs" {
			return p, errors.New("this record has a table call_runs already, and is not of 0.8.0: which program wrote it? Nothing was changed")
		}
		if err := add(o); err != nil {
			return p, fmt.Errorf("make table %s: %w", o.Name, err)
		}
		var cols []string
		if err := each(old, func(r *sql.Rows) error {
			var c string
			err := r.Scan(&c)
			cols = append(cols, quote(c))
			return err
		}, `SELECT name FROM pragma_table_info(?) ORDER BY cid`, o.Name); err != nil {
			return p, err
		}
		p.copied = append(p.copied, copied{o.Name, strings.Join(cols, ", ")})
	}
	for _, o := range fresh {
		if o.Kind != "table" {
			if err := add(o); err != nil {
				return p, fmt.Errorf("make %s %s: %w", o.Kind, o.Name, err)
			}
		}
	}
	for _, o := range had {
		if o.Kind != "table" && !known[o.Name] && add(o) != nil {
			p.left = append(p.left, fmt.Sprintf("the %s %s (it is of a table or column that is no more; it holds no rows of its own)", o.Kind, o.Name))
		}
	}
	if p.objects, err = store.SchemaOf(trial, "main"); err != nil {
		return p, err
	}
	const counters = `SELECT COUNT(*) FROM sqlite_master WHERE name = 'sqlite_sequence'`
	var was, is int
	if err := errors.Join(old.QueryRow(counters).Scan(&was), trial.QueryRow(counters).Scan(&is)); err != nil {
		return p, err
	}
	p.counter = was > 0 && is > 0
	return p, nil
}

// tell says what an earlier release left in the record, and what becomes of it.
func (u *upgrade) tell(p plan) error {
	fresh, err := store.RecordSchema()
	if err != nil {
		return err
	}
	var kept []string
	for _, t := range p.copied {
		if !slices.ContainsFunc(fresh, func(o store.SchemaObject) bool { return o.Kind == "table" && o.Name == t.table }) {
			kept = append(kept, "the table "+t.table)
		}
	}
	for _, e := range p.extra {
		kept = append(kept, "the column "+e.column+" of "+e.table)
	}
	if len(kept) > 0 {
		u.say("An earlier release left these, which nothing reads. They come along as they are: %s.", strings.Join(kept, ", "))
	}
	if len(p.left) > 0 {
		u.say("These stay in the old record only: %s.", strings.Join(p.left, ", "))
	}
	return nil
}

// roomRows is how many rows are written between two looks at the disk.
const roomRows = 2000

// writer writes the new record, in one transaction.
type writer struct {
	u    *upgrade
	tx   *sql.Tx
	dir  string
	rows int
	// pieces and runs are the hashes written, so each is written once.
	pieces map[string]bool
	runs   map[[sha256.Size]byte]bool

	putPiece, putRun *sql.Stmt
}

// row is called before each row: it stops for a signal, and while there is
// still room.
func (w *writer) row() error {
	w.rows++
	if w.rows%roomRows != 0 {
		return nil
	}
	if err := w.u.step("row"); err != nil {
		return err
	}
	free, err := w.u.free(w.dir)
	if err != nil {
		return err
	}
	if free < floor {
		return fmt.Errorf("the disk has %s free, less than this leaves alone (%s). The record is as it was: free some room, then run this again", gb(free), gb(floor))
	}
	return nil
}

func (w *writer) piece(hash string, raw []byte, size, created int64) error {
	if w.pieces[hash] {
		return nil
	}
	w.pieces[hash] = true
	held, kept := store.PackBytes(raw)
	_, err := w.putPiece.Exec(hash, held, size, kept, created)
	return err
}

func (u *upgrade) write(path, part, dir string) error {
	if err := u.step("write"); err != nil {
		return err
	}
	old, err := openFile(path)
	if err != nil {
		return err
	}
	defer old.Close()
	p, err := planOf(old)
	if err != nil {
		return err
	}
	if err := u.tell(p); err != nil {
		return err
	}
	// No journal and no sync: a file cut short is written again from the start,
	// and a whole one is synced once, before it is checked (build).
	nw, err := sql.Open("sqlite", uri(part, "_pragma=journal_mode(OFF)", "_pragma=synchronous(OFF)", "_pragma=temp_store(MEMORY)"))
	if err != nil {
		return err
	}
	defer nw.Close()
	nw.SetMaxOpenConns(1)
	if _, err := nw.Exec(`ATTACH DATABASE ? AS old`, uri(path, "mode=ro", "immutable=1")); err != nil {
		return err
	}
	tx, err := nw.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := u.fill(p, old, tx, dir); err != nil {
		return err
	}
	// The shape last: a file cut short does not say it.
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, store.RecordShape)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if _, err := nw.Exec(`DETACH DATABASE old`); err != nil {
		return err
	}
	return nw.Close()
}

func (u *upgrade) fill(p plan, old *sql.DB, tx *sql.Tx, dir string) error {
	make := func(tables bool) error {
		for _, o := range p.objects {
			if (o.Kind == "table") != tables {
				continue
			}
			if _, err := tx.Exec(o.SQL); err != nil {
				return fmt.Errorf("make %s %s: %w", o.Kind, o.Name, err)
			}
		}
		return nil
	}
	if err := make(true); err != nil {
		return err
	}
	for _, t := range p.copied {
		where := ""
		if t.table == "meta" {
			where = ` WHERE key NOT IN (` + indexMarks + `)`
		}
		if _, err := tx.Exec(`INSERT INTO main.` + quote(t.table) + `(` + t.columns + `) SELECT ` + t.columns + ` FROM old.` + quote(t.table) + where); err != nil {
			return fmt.Errorf("copy table %s: %w", t.table, err)
		}
	}
	if p.counter {
		if _, err := tx.Exec(`DELETE FROM main.sqlite_sequence; INSERT INTO main.sqlite_sequence SELECT * FROM old.sqlite_sequence`); err != nil {
			return fmt.Errorf("copy the counters: %w", err)
		}
	}
	w := &writer{u: u, tx: tx, dir: dir, pieces: map[string]bool{}, runs: map[[sha256.Size]byte]bool{}}
	var err error
	if w.putPiece, err = tx.Prepare(`INSERT INTO pieces(hash, held, size, bytes, created) VALUES(?, ?, ?, ?, ?)`); err != nil {
		return err
	}
	defer w.putPiece.Close()
	if w.putRun, err = tx.Prepare(`INSERT INTO call_runs(hash, held, size, bytes) VALUES(?, ?, ?, ?)`); err != nil {
		return err
	}
	defer w.putRun.Close()
	if err := w.events(old); err != nil {
		return err
	}
	if err := w.oldPieces(old); err != nil {
		return err
	}
	if err := w.calls(old); err != nil {
		return err
	}
	for _, e := range p.extra {
		t, c, key := quote(e.table), quote(e.column), rowKey[e.table]
		if _, err := tx.Exec(`UPDATE main.` + t + ` SET ` + c + ` = o.` + c + ` FROM old.` + t + ` o WHERE o.` + key + ` = main.` + t + `.` + key + ` AND o.` + c + ` IS NOT NULL`); err != nil {
			return fmt.Errorf("copy the column %s of %s: %w", e.column, e.table, err)
		}
	}
	if err := u.step("indexes"); err != nil {
		return err
	}
	return make(false)
}

func (w *writer) events(old *sql.DB) error {
	put, err := w.tx.Prepare(`INSERT INTO events(seq, session, turn, kind, time, client, data, beside) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer put.Close()
	return each(old, func(r *sql.Rows) error {
		var e eventRow
		if err := e.scan(r); err != nil {
			return err
		}
		if err := w.row(); err != nil {
			return err
		}
		data, beside := store.PackEvent([]byte(e.data))
		if _, err := put.Exec(e.seq, e.session, e.turn, e.kind, e.time, e.client, data, beside); err != nil {
			return fmt.Errorf("write event %d: %w", e.seq, err)
		}
		return nil
	}, `SELECT seq, session, turn, kind, time, client, data FROM events ORDER BY seq`)
}

type eventRow struct {
	seq, time                         int64
	session, turn, kind, client, data string
}

func (e *eventRow) scan(r *sql.Rows, more ...any) error {
	return r.Scan(append([]any{&e.seq, &e.session, &e.turn, &e.kind, &e.time, &e.client, &e.data}, more...)...)
}

func (w *writer) oldPieces(old *sql.DB) error {
	return each(old, func(r *sql.Rows) error {
		var hash string
		var raw []byte
		var size, created int64
		if err := r.Scan(&hash, &raw, &size, &created); err != nil {
			return err
		}
		if err := w.row(); err != nil {
			return err
		}
		if size != int64(len(raw)) {
			return fmt.Errorf("piece %s is %d bytes, and its row says %d: this record is not whole, so it was not upgraded", hash, len(raw), size)
		}
		if err := w.piece(hash, raw, size, created); err != nil {
			return fmt.Errorf("write piece %s: %w", hash, err)
		}
		return nil
	}, `SELECT hash, bytes, size, created FROM pieces ORDER BY rowid`)
}

// callRow is a call as the older shape holds it.
type callRow struct {
	exchange, session, vendor, top, pieces string
	time, size                             int64
	topPieces                              []byte
}

const oldCalls = `SELECT exchange, session, vendor, time, size, top, pieces, top_pieces FROM calls ORDER BY rowid`

func (c *callRow) scan(r *sql.Rows) error {
	return r.Scan(&c.exchange, &c.session, &c.vendor, &c.time, &c.size, &c.top, &c.pieces, &c.topPieces)
}

// oldPiece is one entry of the older shape's list, which was JSON.
type oldPiece struct {
	Hash  string `json:"h"`
	Kind  string `json:"k"`
	Label string `json:"l,omitempty"`
}

// parts is the call in the parts 0.8.0 keeps, and the pieces its top is cut into
// here: a release before 0.7.2 kept the top whole.
func (c *callRow) parts() (p store.CallParts, cut []body.TopPiece, err error) {
	var list []oldPiece
	if err := json.Unmarshal([]byte(c.pieces), &list); err != nil {
		return p, nil, errors.New("its list of pieces cannot be read")
	}
	// The same text again: nothing in it that this program does not know.
	if again, err := json.Marshal(list); err != nil || string(again) != c.pieces {
		return p, nil, errors.New("its list of pieces is not as agentbus writes one")
	}
	for _, e := range list {
		p.Pieces = append(p.Pieces, store.PieceEntry(e))
	}
	if c.topPieces != nil {
		p.Skeleton = []byte(c.top)
		p.Top, err = oldTop(c.topPieces)
		return p, nil, err
	}
	p.Skeleton, cut = body.SplitTop([]byte(c.top))
	for _, t := range cut {
		p.Top = append(p.Top, store.TopEntry{At: t.At, Hash: t.Hash()})
	}
	return p, cut, nil
}

// oldTop reads top_pieces: for each piece of the top, its placeholder's offset
// as the gap from the one before (a uvarint), then its 32-byte hash.
func oldTop(b []byte) ([]store.TopEntry, error) {
	var out []store.TopEntry
	at := 0
	for len(b) > 0 {
		gap, n := binary.Uvarint(b)
		if n <= 0 || gap > 1<<40 || len(b) < n+sha256.Size {
			return nil, errors.New("the pieces of its top cannot be read")
		}
		at += int(gap)
		out = append(out, store.TopEntry{At: at, Hash: hex.EncodeToString(b[n : n+sha256.Size])})
		b = b[n+sha256.Size:]
	}
	return out, nil
}

func (w *writer) calls(old *sql.DB) error {
	put, err := w.tx.Prepare(`INSERT INTO calls(exchange, session, vendor, time, size, top, top_list, list) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer put.Close()
	return each(old, func(r *sql.Rows) error {
		var c callRow
		if err := c.scan(r); err != nil {
			return err
		}
		if err := w.row(); err != nil {
			return err
		}
		p, cut, err := c.parts()
		if err != nil {
			return fmt.Errorf("call %s: %w. The record was not upgraded", c.exchange, err)
		}
		for _, t := range cut {
			if err := w.piece(t.Hash(), t.JSON, int64(len(t.JSON)), c.time); err != nil {
				return fmt.Errorf("write a piece of call %s: %w", c.exchange, err)
			}
		}
		top, topList, list, runs, err := store.PackCall(p)
		if err != nil {
			return fmt.Errorf("call %s: %w. The record was not upgraded", c.exchange, err)
		}
		for _, run := range runs {
			if w.runs[run.Hash] {
				continue
			}
			w.runs[run.Hash] = true
			held, kept := store.PackBytes(run.Bytes)
			if _, err := w.putRun.Exec(run.Hash[:], held, len(run.Bytes), kept); err != nil {
				return fmt.Errorf("write a list of call %s: %w", c.exchange, err)
			}
		}
		if _, err := put.Exec(c.exchange, c.session, c.vendor, c.time, c.size, top, topList, list); err != nil {
			return fmt.Errorf("write call %s: %w", c.exchange, err)
		}
		return nil
	}, oldCalls)
}
