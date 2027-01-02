package store

// What a program that writes a record in this shape from one of another needs
// (tools/upgrade080): the schema, and each form's one writer and reader. Nothing
// in the service calls these.

import (
	"database/sql"
	"fmt"
)

// SchemaObject is a table, index or trigger of a record.
type SchemaObject struct{ Kind, Name, Table, SQL string }

// RecordSchema is every object of a new record, in the order they are made:
// the tables, the indexes, then the triggers.
func RecordSchema() ([]SchemaObject, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, fmt.Errorf("store: open: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(recordSchema); err != nil {
		return nil, fmt.Errorf("store: create tables: %w", err)
	}
	return SchemaOf(db, "main")
}

// SchemaOf is the objects of a record open in q, but the search index's, which
// is made again from the record, and SQLite's own.
func SchemaOf(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, schema string) ([]SchemaObject, error) {
	objs, err := schemaOf(q, schema)
	if err != nil {
		return nil, err
	}
	var out []SchemaObject
	for _, kind := range []string{"table", "index", "trigger", "view"} {
		for _, o := range objs {
			if o.kind == kind {
				out = append(out, SchemaObject{o.kind, o.name, o.table, o.sql})
			}
		}
	}
	return out, nil
}

// PackEvent is an event's JSON as its row holds it: data, and beside.
func PackEvent(data []byte) (string, []byte) {
	f := cutEvent(data)
	return f.data, f.beside
}

// UnpackEvent is the event's JSON, from its row's data and beside.
func UnpackEvent(data string, beside []byte) ([]byte, error) {
	return eventForm{data, beside}.whole()
}

// PackBytes is a piece's or a run's bytes as its row holds them: held and
// bytes. Its size is len(b).
func PackBytes(b []byte) (held int, kept []byte) {
	f, kept := pack(b)
	return int(f), kept
}

// UnpackBytes is the raw bytes, from a row's held, size and bytes.
func UnpackBytes(held int, size int64, kept []byte) ([]byte, error) {
	return unpack(form(held), size, kept)
}

// CallParts is what a call's row holds of its request: the skeleton of its top,
// the pieces that go back into it, and the pieces of its body.
type CallParts struct {
	Skeleton []byte
	Top      []TopEntry
	Pieces   []PieceEntry
}

// TopEntry is a piece of a top: where its placeholder is in the skeleton.
type TopEntry struct {
	At   int
	Hash string
}

// PieceEntry is a piece of a call's body.
type PieceEntry struct{ Hash, Kind, Label string }

// CallRun is a row of call_runs: raw, before PackBytes.
type CallRun struct {
	Hash  [32]byte
	Bytes []byte
}

// PackCall is the columns top, top_list and list of a call's row, and the runs
// they name.
func PackCall(p CallParts) (top, topList, list []byte, runs []CallRun, err error) {
	tops := make([]topRef, len(p.Top))
	for i, t := range p.Top {
		tops[i] = topRef{t.At, t.Hash}
	}
	refs := make([]pieceRef, len(p.Pieces))
	for i, r := range p.Pieces {
		refs[i] = pieceRef(r)
	}
	f, err := formOf(p.Skeleton, tops, refs)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	for _, r := range f.runs {
		runs = append(runs, CallRun{r.hash, r.bytes})
	}
	return f.top, f.topList, f.list, runs, nil
}

// CallReader reads calls' parts from a record. Read calls in the order they
// were kept: it holds the runs of the last ones, which the next share.
type CallReader struct {
	q querier
	l *lists
}

// callReaderRuns bounds the runs a CallReader holds: about 15 MB.
const callReaderRuns = 4096

// NewCallReader reads calls from q.
func NewCallReader(q *sql.DB) *CallReader { return &CallReader{q: q, l: newLists(q)} }

// Read is the parts a call's row names.
func (r *CallReader) Read(top, topList, list []byte) (CallParts, error) {
	var p CallParts
	if len(r.l.runs) > callReaderRuns {
		r.l = newLists(r.q)
	}
	var err error
	if p.Skeleton, err = readRun(r.q, top); err != nil {
		return p, err
	}
	tops, err := readTopList(r.q, topList)
	if err != nil {
		return p, err
	}
	for _, t := range tops {
		p.Top = append(p.Top, TopEntry{t.at, t.hash})
	}
	refs, err := r.l.pieces(list)
	if err != nil {
		return p, err
	}
	for _, e := range refs {
		p.Pieces = append(p.Pieces, PieceEntry(e))
	}
	return p, nil
}
