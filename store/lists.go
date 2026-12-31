package store

// A call's lists. A call's body is an ordered list of pieces, and each call
// of a session repeats the list of the call before it, with a few entries
// more. So a list is cut into runs of listRun entries, and each run is kept
// once in call_runs, under the SHA-256 of its bytes, as a piece is. The list
// of a top's pieces goes the same way, and a top's skeleton is one run: calls
// repeat it too. A call's row names its runs, so it depends on no other
// call's row. (2026-12-31: 25.6 KB of list a call as JSON, 1.7 KB in runs.)
//
// This file is the one place that writes and reads these forms.
//
// A row's list (calls.list, calls.top_list) is the number of entries, a
// uvarint, then the 32-byte hash of each run in order. Every run but the last
// has listRun entries, so entry n is found by reading one run.
//
// A run of a piece list holds, for each entry, the piece's 32-byte hash, then
// its kind and its label, each a uvarint length and its bytes. A run of a
// top's list holds, for each entry, its placeholder's offset in the skeleton
// as the gap from the entry before it, the run's first from the last of the
// run before (a uvarint), then the piece's 32-byte hash.

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/staysup/agentbus/body"
)

// listRun is how many entries a run holds. Measured on the record: runs of
// 16 take 1.4 KB a call, of 32 1.7 KB, of 64 2.2 KB. Fewer entries mean more
// rows to read a call from.
const listRun = 32

const listsSchema = `
CREATE TABLE IF NOT EXISTS call_runs (
	hash    BLOB    PRIMARY KEY,
	held    INTEGER NOT NULL,
	size    INTEGER NOT NULL,
	bytes   BLOB    NOT NULL
);
`

// errList means a call's list, or a run of one, is not what this file writes.
var errList = errors.New("store: a call's list is not readable")

// pieceRef is one entry of a call's piece list.
type pieceRef struct {
	Hash, Kind, Label string
}

// topRef is one piece of a call's top: its placeholder's offset in the
// skeleton, and its hash.
type topRef struct {
	at   int
	hash string
}

// run is one row of call_runs to keep.
type run struct {
	hash  [sha256.Size]byte
	bytes []byte
}

func newRun(b []byte) run { return run{sha256.Sum256(b), b} }

func appendText(b []byte, s string) []byte {
	return append(binary.AppendUvarint(b, uint64(len(s))), s...)
}

func appendHash(b []byte, h string) ([]byte, error) {
	raw, err := hex.DecodeString(h)
	if err != nil || len(raw) != sha256.Size || hex.EncodeToString(raw) != h {
		return nil, fmt.Errorf("store: %q is not a piece's hash", h)
	}
	return append(b, raw...), nil
}

// listOf cuts n entries into runs, each entry written by add, and answers
// the row's list and its runs.
func listOf(n int, add func(b []byte, i int) ([]byte, error)) (list []byte, runs []run, err error) {
	list = binary.AppendUvarint(nil, uint64(n))
	for i := 0; i < n; i += listRun {
		var b []byte
		for j := i; j < min(i+listRun, n); j++ {
			if b, err = add(b, j); err != nil {
				return nil, nil, err
			}
		}
		r := newRun(b)
		list = append(list, r.hash[:]...)
		runs = append(runs, r)
	}
	return list, runs, nil
}

// callForm is what a call's row holds of its top and lists, and the runs
// they name.
type callForm struct {
	top, topList, list []byte
	runs               []run
}

// formOf is the kept form of a call: the skeleton of its top, the pieces the
// top names, and the pieces the call names.
func formOf(skeleton []byte, tops []topRef, refs []pieceRef) (callForm, error) {
	var f callForm
	sk := newRun(skeleton)
	f.top, f.runs = sk.hash[:], []run{sk}
	at := 0
	topList, topRuns, err := listOf(len(tops), func(b []byte, i int) ([]byte, error) {
		b = binary.AppendUvarint(b, uint64(tops[i].at-at))
		at = tops[i].at
		return appendHash(b, tops[i].hash)
	})
	if err != nil {
		return f, err
	}
	list, runs, err := listOf(len(refs), func(b []byte, i int) ([]byte, error) {
		b, err := appendHash(b, refs[i].Hash)
		if err != nil {
			return nil, err
		}
		return appendText(appendText(b, refs[i].Kind), refs[i].Label), nil
	})
	if err != nil {
		return f, err
	}
	f.topList, f.list = topList, list
	f.runs = append(append(f.runs, topRuns...), runs...)
	return f, nil
}

// runNames are the runs a row's list names, and its number of entries.
func runNames(list []byte) (names [][]byte, n int, err error) {
	count, w := binary.Uvarint(list)
	hashes := list[max(w, 0):]
	if w <= 0 || count > 1<<31 || uint64(len(hashes)) != (count+listRun-1)/listRun*sha256.Size {
		return nil, 0, errList
	}
	for ; len(hashes) > 0; hashes = hashes[sha256.Size:] {
		names = append(names, hashes[:sha256.Size])
	}
	return names, int(count), nil
}

// readRun reads a run's bytes.
func readRun(q querier, hash []byte) ([]byte, error) {
	var f form
	var size int64
	var b []byte
	if err := q.QueryRow(`SELECT held, size, bytes FROM call_runs WHERE hash = ?`, hash).Scan(&f, &size, &b); err != nil {
		return nil, fmt.Errorf("store: read a call's list: %w", err)
	}
	return unpack(f, size, b)
}

func takeText(b []byte) (string, []byte, error) {
	n, w := binary.Uvarint(b)
	if w <= 0 || n > uint64(len(b)-w) {
		return "", nil, errList
	}
	return string(b[w : w+int(n)]), b[w+int(n):], nil
}

func decodePieceRun(b []byte) ([]pieceRef, error) {
	out := make([]pieceRef, 0, listRun)
	for len(b) > 0 {
		if len(b) < sha256.Size {
			return nil, errList
		}
		r := pieceRef{Hash: hex.EncodeToString(b[:sha256.Size])}
		var err error
		if r.Kind, b, err = takeText(b[sha256.Size:]); err != nil {
			return nil, err
		}
		if r.Label, b, err = takeText(b); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// decodeTopRun is the entries of a run of a top's list, each at the gap from
// the one before it.
func decodeTopRun(b []byte) ([]topRef, error) {
	var out []topRef
	for len(b) > 0 {
		gap, w := binary.Uvarint(b)
		if w <= 0 || gap > 1<<40 || len(b) < w+sha256.Size {
			return nil, errList
		}
		out = append(out, topRef{at: int(gap), hash: hex.EncodeToString(b[w : w+sha256.Size])})
		b = b[w+sha256.Size:]
	}
	return out, nil
}

// lists reads calls' piece lists from q. It keeps each run it has read, so
// calls that share runs read them once: a walk over a session's calls reads
// what each call adds.
type lists struct {
	q    querier
	runs map[string][]pieceRef
}

func newLists(q querier) *lists { return &lists{q: q, runs: map[string][]pieceRef{}} }

func (l *lists) run(hash []byte) ([]pieceRef, error) {
	if r, ok := l.runs[string(hash)]; ok {
		return r, nil
	}
	b, err := readRun(l.q, hash)
	if err != nil {
		return nil, err
	}
	r, err := decodePieceRun(b)
	if err != nil {
		return nil, err
	}
	l.runs[string(hash)] = r
	return r, nil
}

// pieces is the piece list a row's list names.
func (l *lists) pieces(list []byte) ([]pieceRef, error) {
	names, n, err := runNames(list)
	if err != nil {
		return nil, err
	}
	out := make([]pieceRef, 0, min(n, len(names)*listRun))
	for _, h := range names {
		r, err := l.run(h)
		if err != nil {
			return nil, err
		}
		out = append(out, r...)
	}
	if len(out) != n {
		return nil, errList
	}
	return out, nil
}

// piece is entry n of the piece list a row's list names, and how many it
// has. ok is false when it has no entry n.
func (l *lists) piece(list []byte, n int) (r pieceRef, count int, ok bool, err error) {
	names, count, err := runNames(list)
	if err != nil || n < 0 || n >= count {
		return r, count, false, err
	}
	run, err := l.run(names[n/listRun])
	if err != nil {
		return r, count, false, err
	}
	if len(run) != min(listRun, count-n/listRun*listRun) {
		return r, count, false, errList
	}
	return run[n%listRun], count, true, nil
}

// readTopList reads the pieces of a top from a row's top_list.
func readTopList(q querier, list []byte) ([]topRef, error) {
	names, n, err := runNames(list)
	if err != nil {
		return nil, err
	}
	var out []topRef
	at := 0
	for _, h := range names {
		b, err := readRun(q, h)
		if err != nil {
			return nil, err
		}
		run, err := decodeTopRun(b)
		if err != nil {
			return nil, err
		}
		for _, r := range run {
			at += r.at
			out = append(out, topRef{at: at, hash: r.hash})
		}
	}
	if len(out) != n {
		return nil, errList
	}
	return out, nil
}

// readTop is a call's whole top: its skeleton with its pieces, which piece
// reads, put back.
func readTop(q querier, piece func(hash string) ([]byte, error), top, topList []byte) (json.RawMessage, error) {
	skeleton, err := readRun(q, top)
	if err != nil {
		return nil, err
	}
	refs, err := readTopList(q, topList)
	if err != nil {
		return nil, err
	}
	at := make([]int, len(refs))
	got := make([][]byte, len(refs))
	seen := map[string][]byte{}
	for i, r := range refs {
		b, ok := seen[r.hash]
		if !ok {
			if b, err = piece(r.hash); err != nil {
				return nil, fmt.Errorf("store: read a piece: %w", err)
			}
			seen[r.hash] = b
		}
		at[i], got[i] = r.at, b
	}
	whole, err := body.JoinTop(skeleton, at, got)
	if err != nil {
		return nil, fmt.Errorf("store: read a call's top: %w", err)
	}
	return whole, nil
}

// lacked are the hashes, in hex, of those given that table holds no row of.
func lacked(q querier, table string, hashes []string) ([]string, error) {
	if len(hashes) == 0 {
		return nil, nil
	}
	b, err := json.Marshal(hashes)
	if err != nil {
		return nil, err
	}
	key := "j.value"
	if table == "call_runs" {
		key = "unhex(j.value)"
	}
	rows, err := q.Query(`SELECT j.value FROM json_each(?) j WHERE NOT EXISTS (SELECT 1 FROM `+table+` WHERE hash = `+key+`)`, string(b))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// keepRuns writes the runs of f the record does not hold, in the transaction
// that writes the call that names them, so a call never names one that is
// not there. A sweep running now keeps every one of them. Called with s.mu
// held.
func (s *Store) keepRuns(tx *sql.Tx, runs []run) error {
	byHash := make(map[string]run, len(runs))
	hashes := make([]string, 0, len(runs))
	for _, r := range runs {
		h := hex.EncodeToString(r.hash[:])
		if _, ok := byHash[h]; !ok {
			byHash[h] = r
			hashes = append(hashes, h)
		}
		s.noteNamed(runNote + h)
	}
	missing, err := lacked(tx, "call_runs", hashes)
	if err != nil {
		return err
	}
	for _, h := range missing {
		r := byHash[h]
		f, b := pack(r.bytes)
		if _, err := tx.Exec(`INSERT INTO call_runs(hash, held, size, bytes) VALUES(?, ?, ?, ?)`, r.hash[:], f, len(r.bytes), b); err != nil {
			return err
		}
	}
	return nil
}

// runNote is before a run's hash in a sweep's journal, which a piece's hash
// is in as it is (noteNamed).
const runNote = "run "

// unreadable says a list could not be read for what it holds, not for a read
// that failed: a reader that passes over such a call goes on.
func unreadable(err error) bool { return errors.Is(err, errList) || errors.Is(err, errHeld) }

// namedKind is what a call's row names by a hash.
type namedKind int

const (
	namedRun namedKind = iota
	namedPiece
)

// What a call's row names a run as: bits, as one run could be named twice.
const (
	runSkeleton = 1 << iota
	runOfTop
	runOfCall
)

// runsOfCalls are the runs the calls name, each once, in the order they are
// first named, and what each is named as.
func runsOfCalls(q querier) (order []string, kinds map[string]int, err error) {
	kinds = map[string]int{}
	add := func(h []byte, kind int) {
		if kinds[string(h)] == 0 {
			order = append(order, string(h))
		}
		kinds[string(h)] |= kind
	}
	err = eachRow(q, func(r *sql.Rows) error {
		var top, topList, list []byte
		if err := r.Scan(&top, &topList, &list); err != nil {
			return err
		}
		add(top, runSkeleton)
		for i, l := range [][]byte{topList, list} {
			names, _, err := runNames(l)
			if err != nil {
				return err
			}
			for _, h := range names {
				add(h, runOfTop<<i)
			}
		}
		return nil
	}, `SELECT top, top_list, list FROM calls ORDER BY rowid`)
	return order, kinds, err
}

// namedByCalls calls f with the hash, in hex, of every run and piece the
// calls name. Each run is read once. A list that cannot be read is an error:
// it could name anything.
func namedByCalls(q querier, f func(kind namedKind, hash string) error) error {
	order, kinds, err := runsOfCalls(q)
	if err != nil {
		return err
	}
	for _, h := range order {
		if err := f(namedRun, hex.EncodeToString([]byte(h))); err != nil {
			return err
		}
		if kinds[h] == runSkeleton {
			continue
		}
		b, err := readRun(q, []byte(h))
		if err != nil {
			return err
		}
		if kinds[h]&runOfTop != 0 {
			refs, err := decodeTopRun(b)
			if err != nil {
				return err
			}
			for _, r := range refs {
				if err := f(namedPiece, r.hash); err != nil {
					return err
				}
			}
		}
		if kinds[h]&runOfCall != 0 {
			refs, err := decodePieceRun(b)
			if err != nil {
				return err
			}
			for _, r := range refs {
				if err := f(namedPiece, r.Hash); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
