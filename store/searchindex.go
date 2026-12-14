package store

// The search index (his ruling, 2026-12-10, 0.6.16 recording): a helper of
// Search, never a second source of truth. It says which kept pieces cannot
// hold a query, so Search does not read them; every piece it may hold is read
// and matched as before, by the one matcher (search.go). So Search gives the
// same hits with the index full, empty or half filled; only how much it reads
// changes.
//
// What it holds: for each piece of the pieces table, by the piece's rowid,
// the text Search reads in it (indexText), each character folded to one of
// its case (canon), in an FTS5 table with the trigram tokenizer, case
// sensitive (its own folding is not Go's). The table keeps no copy of the
// text (contentless): a snippet is cut from the piece, as before. A query of
// fewer than three characters cannot use a trigram index, and reads every
// piece, as before.
//
// How far it is filled is one row of meta, search_index: its version and the
// highest piece rowid indexed, written in the same transaction as the rows
// it covers. A piece above the mark is read as if there were no index. A
// version other than this build's, or no table, is no index: the feeder
// drops what is there, makes the table again and fills it from the start.
// Dropping the table by hand does the same. Pieces are never deleted
// (calls.go), so a rowid names one piece for the store's life.
//
// The feeder runs only where it is started (StartSearchIndex: control's
// store), in the background, a batch of pieces per transaction under the
// writer's lock, so an append waits for at most one batch. A kept call,
// reply or piece wakes it. Nothing waits for it at startup.
//
// Prior art: SQLite's own FTS5 trigram tokenizer gives LIKE-style substring
// matching from an index; Kubernetes' informer caches and LiteLLM's daily
// spend tables are both rebuildable views beside the rows they come from.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// searchIndexVersion is the index's shape: a change to indexText or canon
// raises it, and the feeder fills the index again.
const searchIndexVersion = 1

// searchIndexBatch bounds one feeder transaction: so many pieces, or so many
// bytes of them.
const (
	searchIndexBatch      = 512
	searchIndexBatchBytes = 8 << 20
)

const searchIndexTable = `CREATE VIRTUAL TABLE search_index USING fts5(text, content='', contentless_delete=1, tokenize='trigram case_sensitive 1')`

// indexer is the feeder's state: one per store, started once.
type indexer struct {
	wake chan struct{}
	stop chan struct{}
	done chan struct{}
	once sync.Once // closes stop
}

// StartSearchIndex starts the feeder that fills the search index in the
// background, and keeps it filled as pieces are kept. Close stops it. A
// second call does nothing. logf, when set, hears of a batch that failed;
// the next wake tries again.
func (s *Store) StartSearchIndex(logf func(string, ...any)) {
	s.mu.Lock()
	if s.closed || s.idxStopped || s.idx != nil || s.lock == nil {
		s.mu.Unlock()
		return
	}
	ix := &indexer{wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
	s.idx = ix
	s.mu.Unlock()
	ix.wake <- struct{}{}
	go func() {
		defer close(ix.done)
		for {
			select {
			case <-ix.stop:
				return
			case <-ix.wake:
			}
			for {
				more, err := s.indexBatch(0)
				if err != nil {
					if logf != nil && !errors.Is(err, ErrClosed) {
						logf("store.search_index_failed")
					}
					break
				}
				if !more {
					break
				}
				select {
				case <-ix.stop:
					return
				default:
				}
			}
		}
	}()
}

// wakeIndex tells the feeder a piece was kept. It never waits.
func (s *Store) wakeIndex() {
	if ix := s.idx; ix != nil {
		select {
		case ix.wake <- struct{}{}:
		default:
		}
	}
}

// stopIndex stops the feeder and waits for it, before Close takes the lock.
// It may be called more than once, and at once: the stop is closed once.
// After it no feeder starts, so none outlives Close's handles.
func (s *Store) stopIndex() {
	s.mu.Lock()
	ix := s.idx
	s.idxStopped = true
	s.mu.Unlock()
	if ix == nil {
		return
	}
	ix.once.Do(func() { close(ix.stop) })
	<-ix.done
}

// fillSearchIndex fills the index up to piece rowid upTo (0: every piece),
// at once: a test's way to have it full or half filled.
func (s *Store) fillSearchIndex(upTo int64) error {
	for {
		more, err := s.indexBatch(upTo)
		if err != nil || !more {
			return err
		}
	}
}

// readMark is the index's version and mark as meta holds them; 0, 0 for
// none.
func readMark(q interface {
	QueryRow(string, ...any) *sql.Row
}) (version int, mark int64, err error) {
	var v string
	err = q.QueryRow(`SELECT value FROM meta WHERE key = 'search_index'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	a, b, ok := strings.Cut(v, " ")
	version, err1 := strconv.Atoi(a)
	mark, err2 := strconv.ParseInt(b, 10, 64)
	if !ok || err1 != nil || err2 != nil {
		return 0, 0, nil // a mark this build cannot read is no index
	}
	return version, mark, nil
}

func writeMark(tx *sql.Tx, mark int64) error {
	_, err := tx.Exec(`INSERT INTO meta(key, value) VALUES('search_index', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, strconv.Itoa(searchIndexVersion)+" "+strconv.FormatInt(mark, 10))
	return err
}

// indexBatch indexes the next batch of pieces past the mark, up to rowid
// upTo when it is not 0, and says whether there may be more.
func (s *Store) indexBatch(upTo int64) (more bool, err error) {
	if err := s.ensureSearchIndex(); err != nil {
		return false, err
	}
	_, mark, err := readMark(s.r)
	if err != nil {
		return false, fmt.Errorf("store: search index: %w", err)
	}
	query := `SELECT rowid, bytes FROM pieces WHERE rowid > ? ORDER BY rowid LIMIT ?`
	args := []any{mark, searchIndexBatch}
	if upTo > 0 {
		query = `SELECT rowid, bytes FROM pieces WHERE rowid > ? AND rowid <= ? ORDER BY rowid LIMIT ?`
		args = []any{mark, upTo, searchIndexBatch}
	}
	rows, err := s.r.Query(query, args...)
	if err != nil {
		return false, fmt.Errorf("store: search index: %w", err)
	}
	type row struct {
		id   int64
		text string
	}
	var batch []row
	size := 0
	for rows.Next() && size < searchIndexBatchBytes {
		var id int64
		var b []byte
		if err := rows.Scan(&id, &b); err != nil {
			rows.Close()
			return false, fmt.Errorf("store: search index: %w", err)
		}
		size += len(b)
		batch = append(batch, row{id, indexText(b)})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, fmt.Errorf("store: search index: %w", err)
	}
	rows.Close()
	if len(batch) == 0 {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false, ErrClosed
	}
	tx, err := s.w.Begin()
	if err != nil {
		return false, fmt.Errorf("store: search index: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// Only one feeder moves the mark; a mark moved meanwhile (a second
	// store handle, a test's fill) makes this batch's work be done again.
	v, now, err := readMark(tx)
	if err != nil {
		return false, fmt.Errorf("store: search index: %w", err)
	}
	if v != searchIndexVersion || now != mark {
		return true, nil
	}
	ins, err := tx.Prepare(`INSERT INTO search_index(rowid, text) VALUES(?, ?)`)
	if err != nil {
		return false, fmt.Errorf("store: search index: %w", err)
	}
	defer ins.Close()
	for _, r := range batch {
		if r.text == "" {
			continue
		}
		if _, err := ins.Exec(r.id, r.text); err != nil {
			return false, fmt.Errorf("store: search index: %w", err)
		}
	}
	if err := writeMark(tx, batch[len(batch)-1].id); err != nil {
		return false, fmt.Errorf("store: search index: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("store: search index: %w", err)
	}
	return true, nil
}

// ensureSearchIndex makes the index's table and mark when they are not this
// build's: no table (a new store, or one dropped by hand) or another
// version. What was there is dropped, and the mark starts at 0.
func (s *Store) ensureSearchIndex() error {
	v, _, err := readMark(s.r)
	if err != nil {
		return fmt.Errorf("store: search index: %w", err)
	}
	var n int
	if err := s.r.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'search_index'`).Scan(&n); err != nil {
		return fmt.Errorf("store: search index: %w", err)
	}
	if v == searchIndexVersion && n == 1 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	tx, err := s.w.Begin()
	if err != nil {
		return fmt.Errorf("store: search index: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DROP TABLE IF EXISTS search_index`); err != nil {
		return fmt.Errorf("store: search index: %w", err)
	}
	if _, err := tx.Exec(searchIndexTable); err != nil {
		return fmt.Errorf("store: search index: %w", err)
	}
	if err := writeMark(tx, 0); err != nil {
		return fmt.Errorf("store: search index: %w", err)
	}
	return tx.Commit()
}

// pieceFilter is what the index says of one query: the pieces, by hash,
// that the index has read and that cannot hold it (cannot). Any other
// piece is read: one that may hold the query, and one the index has not
// read yet, kept after the filter was made included. A nil filter says
// nothing: every piece is read.
type pieceFilter struct {
	cannot map[string]bool
}

// searchFilterChunk bounds the hashes one filter query names, under
// SQLite's limit on a statement's parameters.
const searchFilterChunk = 500

// searchFilter asks the index which of hashes, a session's pieces, cannot
// hold q. nil when it cannot say: no index of this version, or a query of
// fewer than three characters. What it keeps is as large as the session,
// never the store (Codex, 2026-12-12: a filter of the whole store's pieces
// made a small session's search 1,000 times slower): the session's pieces
// are looked up by hash, and the index's matches are run once and kept
// only for them. The mark and both reads come from one read transaction,
// one snapshot, so a rebuild meanwhile cannot pair a mark with another
// index; a piece kept meanwhile is past the mark, and read.
func (s *Store) searchFilter(q string, hashes []string) *pieceFilter {
	folded := foldText(q)
	if utf8.RuneCountInString(folded) < 3 {
		return nil
	}
	tx, err := s.r.Begin()
	if err != nil {
		return nil
	}
	defer func() { _ = tx.Rollback() }()
	v, mark, err := readMark(tx)
	if err != nil || v != searchIndexVersion || mark == 0 {
		return nil
	}
	// The session's indexed pieces, by rowid.
	indexed := map[int64]string{}
	lo, hi := int64(-1), int64(-1) // the session's span of indexed rowids
	for len(hashes) > 0 {
		n := min(len(hashes), searchFilterChunk)
		args := []any{mark}
		for _, h := range hashes[:n] {
			args = append(args, h)
		}
		hashes = hashes[n:]
		rows, err := tx.Query(`SELECT rowid, hash FROM pieces WHERE rowid <= ? AND hash IN (?`+strings.Repeat(",?", n-1)+`)`, args...)
		if err != nil {
			return nil
		}
		for rows.Next() {
			var id int64
			var h string
			if rows.Scan(&id, &h) != nil {
				rows.Close()
				return nil
			}
			indexed[id] = h
			if lo < 0 || id < lo {
				lo = id
			}
			hi = max(hi, id)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil
		}
	}
	if len(indexed) == 0 {
		return &pieceFilter{} // nothing indexed: every piece is read
	}
	// The index's matches, once, within the session's span of rowids: a
	// session's piece among them may hold q. Pieces are kept in time order,
	// so the span is the session's lifetime, and the index reads only the
	// matches kept in it, never the rest of the store's (Codex, 2026-12-12:
	// 50,000 matches in other sessions made a one-piece session's filter
	// 660 times slower). The rowid range is FTS5's own bound on what a
	// MATCH reads, as a log search narrows by time first.
	match := `"` + strings.ReplaceAll(folded, `"`, `""`) + `"`
	rows, err := tx.Query(`SELECT rowid FROM search_index WHERE search_index MATCH ? AND rowid >= ? AND rowid <= ?`, match, lo, hi)
	if err != nil {
		return nil // no table, or a read that failed: read every piece
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if rows.Scan(&id) != nil {
			return nil
		}
		if s.indexMatchRead != nil {
			s.indexMatchRead()
		}
		delete(indexed, id)
	}
	if rows.Err() != nil {
		return nil
	}
	f := &pieceFilter{cannot: make(map[string]bool, len(indexed))}
	for _, h := range indexed {
		f.cannot[h] = true
	}
	return f
}

// skips says the piece named hash cannot hold the query.
func (f *pieceFilter) skips(hash string) bool {
	return f != nil && f.cannot[hash]
}

// indexText is the text Search reads in a piece (matcher.find): every string
// value outside skipKeys when the piece is JSON, else its bytes, folded
// (foldText), the values apart by a separator. It holds every string the
// matcher may match, so a piece whose text lacks a query's folded form
// cannot match it.
func indexText(data []byte) string {
	var v any
	if json.Unmarshal(data, &v) != nil {
		return foldText(string(data))
	}
	var b strings.Builder
	walk(v, "", func(text, _ string) bool {
		foldInto(&b, text)
		b.WriteRune(indexSep)
		return false
	})
	return b.String()
}

// indexSep parts two string values in the index, and stands for NUL, which
// the index is never given: a match across it is only a piece read in vain.
const indexSep = '\x01'

// foldText is s with each character as canon gives it, read as the matcher
// reads it (a byte that is not UTF-8 is U+FFFD).
func foldText(s string) string {
	var b strings.Builder
	foldInto(&b, s)
	return b.String()
}

func foldInto(b *strings.Builder, s string) {
	b.Grow(len(s))
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			b.WriteByte(asciiCanon[c])
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		b.WriteRune(canon(r))
		i += size
	}
}

// canon is the smallest rune of r's case orbit (unicode.SimpleFold): two
// runes the matcher holds equal (foldsTo) have the same canon. NUL is
// indexSep.
func canon(r rune) rune {
	m := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		if f < m {
			m = f
		}
	}
	if m == 0 {
		return indexSep
	}
	return m
}

// asciiCanon is canon of each ASCII byte. Every ASCII rune's orbit has an
// ASCII smallest rune: K's holds the Kelvin sign, s's the long s, both above
// ASCII.
var asciiCanon = func() (t [utf8.RuneSelf]byte) {
	for c := range t {
		t[c] = byte(canon(rune(c)))
	}
	return t
}()
