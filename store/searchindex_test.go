package store

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/testwait"
)

// searchIndexMode is the state the search tests' helper (search) puts the
// index in before each search: "" none, or one of indexModes.
var searchIndexMode string

var indexModes = []string{"empty", "half", "full"}

// withIndex puts s's search index in mode: empty (made, nothing in it),
// half (every piece up to half the highest rowid) or full.
func withIndex(t testing.TB, s *Store, mode string) {
	t.Helper()
	if mode == "" {
		return
	}
	if err := s.ensureSearchIndex(); err != nil {
		t.Fatal(err)
	}
	var top int64
	if err := s.r.QueryRow(`SELECT COALESCE(MAX(rowid), 0) FROM pieces`).Scan(&top); err != nil {
		t.Fatal(err)
	}
	switch mode {
	case "half":
		if top /= 2; top == 0 {
			return
		}
	case "empty":
		return
	}
	if err := s.fillSearchIndex(top); err != nil {
		t.Fatal(err)
	}
}

// Every case of search_test.go passes with the index empty, half filled and
// full (his ruling, 2026-12-10): the index only saves reads, it never
// changes a hit, a page or a cursor.
func TestSearchCasesWithTheIndex(t *testing.T) {
	cases := map[string]func(*testing.T){
		"FindsEachPlaceOnceNewestFirst": TestSearchFindsEachPlaceOnceNewestFirst,
		"NoMatch":                       TestSearchNoMatch,
		"Pages":                         TestSearchPages,
		"Budgets":                       TestSearchBudgets,
		"NULAndUnicode":                 TestSearchNULAndUnicode,
		"CallPiece":                     TestCallPiece,
		"SkipsCodexToolItems":           TestSearchSkipsCodexToolItems,
		"ReplyWithoutItsRequest":        TestSearchReplyWithoutItsRequest,
		"AcrossReplies":                 TestSearchAcrossReplies,
		"CodexReplyItemsOnce":           TestSearchCodexReplyItemsOnce,
	}
	t.Cleanup(func() { searchIndexMode = "" })
	for _, mode := range indexModes {
		for name, f := range cases {
			t.Run(mode+"/"+name, func(t *testing.T) {
				searchIndexMode = mode
				defer func() { searchIndexMode = "" }()
				f(t)
			})
		}
	}
}

// manyPieces keeps n calls of session s1, each with one user message; the
// messages whose number is in hits say needle, the rest say hay.
func manyPieces(t *testing.T, s *Store, n int, hits map[int]bool) {
	t.Helper()
	now := time.Unix(1793858039, 0).UTC()
	for i := range n {
		word := "hay"
		if hits[i] {
			word = "a NEEDLE"
		}
		x := fmt.Sprintf("x-%d", i)
		msg := fmt.Sprintf(`{"role":"user","content":"message %d holds %s"}`, i, word)
		if err := s.KeepCall(body.Call{Exchange: x, Session: "s1", Vendor: "anthropic", Time: now,
			Request: body.Request{Top: json.RawMessage(`{}`), Pieces: []body.Piece{{Kind: body.Message, Label: "user", JSON: json.RawMessage(msg)}}}}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.Append(event.Event{ID: "evt_" + x, Kind: event.ModelRequested, Session: "s1", Turn: "t_1", Exchange: x, Time: now}); err != nil {
			t.Fatal(err)
		}
	}
}

// With the index full, Search reads only the pieces that may hold the query;
// half filled, the matching ones and every piece past the mark. The hits are
// the same each way. A query too short for a trigram reads every piece.
func TestSearchIndexSkipsPiecesThatCannotMatch(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	hits := map[int]bool{3: true, 17: true, 18: true}
	manyPieces(t, s, 40, hits)
	reads := 0
	s.pieceRead = func(string) { reads++ }
	run := func(q string) []string {
		t.Helper()
		reads = 0
		res, err := s.Search(SearchQuery{Session: "s1", Q: q, Limit: 100, MaxBytes: SearchPageBytes, MaxScan: SearchScanBytes})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, h := range res.Hits {
			out = append(out, h.Call)
		}
		return out
	}
	none := run("needle")
	if reads != 40 || len(none) != 3 {
		t.Fatalf("no index: %d reads, hits %v", reads, none)
	}
	withIndex(t, s, "half")
	if got := run("needle"); fmt.Sprint(got) != fmt.Sprint(none) || reads != 3+20 {
		t.Errorf("half filled: %d reads (want the 3 matches, all below the mark, and the 20 pieces above it), hits %v", reads, got)
	}
	withIndex(t, s, "full")
	if got := run("needle"); fmt.Sprint(got) != fmt.Sprint(none) || reads != 3 {
		t.Errorf("full: %d reads, want 3; hits %v", reads, got)
	}
	if got := run("ne"); reads != 40 || len(got) != 3 {
		t.Errorf("a two-character query: %d reads, want every piece; hits %v", reads, got)
	}
	if got := run("absent from all"); reads != 0 || len(got) != 0 {
		t.Errorf("a query nothing holds: %d reads, hits %v", reads, got)
	}
}

// The index is a helper: dropped by hand, or of another version, the feeder
// makes it again and fills it, and Search gives the same answers before,
// while it is gone, and after. The feeder runs in the background, woken by
// kept pieces, and stops with the store.
func TestSearchIndexDroppedAndRefilled(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	manyPieces(t, s, 30, map[int]bool{5: true, 25: true})
	want := search(t, s, SearchQuery{Q: "needle"})
	full := func() bool {
		v, mark, err := readMark(s.r)
		var top int64
		_ = s.r.QueryRow(`SELECT MAX(rowid) FROM pieces`).Scan(&top)
		return err == nil && v == searchIndexVersion && mark == top
	}
	s.StartSearchIndex(t.Logf)
	testwait.Until(t, "the feeder to fill the index", full)
	same := func(when string) {
		t.Helper()
		got := search(t, s, SearchQuery{Q: "needle"})
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(want)
		if string(a) != string(b) {
			t.Errorf("%s:\n%s\nwant\n%s", when, a, b)
		}
	}
	same("filled by the feeder")
	// More pieces wake it.
	manyPieces(t, s, 31, map[int]bool{30: true})
	want = search(t, s, SearchQuery{Q: "needle"})
	testwait.Until(t, "the feeder to index the new piece", full)
	same("after a new piece")
	// Dropped by hand: Search reads every piece meanwhile, and the next wake
	// fills it again.
	s.mu.Lock()
	if _, err := s.w.Exec(`DROP TABLE search_index`); err != nil {
		t.Fatal(err)
	}
	s.mu.Unlock()
	same("with the table dropped")
	s.wakeIndex()
	testwait.Until(t, "the feeder to fill it again", func() bool {
		var n int
		_ = s.r.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'search_index'`).Scan(&n)
		return n == 1 && full()
	})
	same("refilled")
	// Another version's mark: no index until it is filled again.
	s.mu.Lock()
	if _, err := s.w.Exec(`UPDATE meta SET value = '0 999999' WHERE key = 'search_index'`); err != nil {
		t.Fatal(err)
	}
	s.mu.Unlock()
	same("with another version's mark")
	s.wakeIndex()
	testwait.Until(t, "the feeder to fill this version", full)
	same("this version again")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

// The index never hides a match: whenever the matcher finds a query in a
// text, the text's folded form holds the query's folded form. Checked on
// random texts of the runes whose folding is unusual: the Kelvin sign and
// k, the long s and s, the three sigmas, dotted and dotless i, NUL, the
// separator itself and a byte that is not UTF-8.
func TestSearchIndexFoldingKeepsEveryMatch(t *testing.T) {
	alphabet := []string{"k", "K", "\u212A", "s", "S", "ſ", "Σ", "σ", "ς", "i", "I", "İ", "ı", "é", "É", "\x00", "\x01", "\xff", " ", "a"}
	rnd := rand.New(rand.NewPCG(1, 2))
	word := func(n int) string {
		var b strings.Builder
		for range n {
			b.WriteString(alphabet[rnd.IntN(len(alphabet))])
		}
		return b.String()
	}
	for range 20000 {
		text, q := word(12), word(1+rnd.IntN(4))
		if newMatcher(q).match(text) && !strings.Contains(foldText(text), foldText(q)) {
			t.Fatalf("the matcher finds %q in %q, the index would not: %q in %q", q, text, foldText(q), foldText(text))
		}
	}
	// And in a JSON piece: only the strings Search reads.
	piece := []byte(`{"type":"text","id":"toolu_NEEDLE","text":"the \u212Aelvin scale"}`)
	if it := indexText(piece); !strings.Contains(it, foldText("kelvin")) || strings.Contains(it, foldText("toolu")) {
		t.Errorf("index text %q", it)
	}
}

// allHashes is every piece's hash, in the order they were kept.
func allHashes(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.r.Query(`SELECT hash FROM pieces ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var all []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			t.Fatal(err)
		}
		all = append(all, h)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return all
}

// The filter skips only pieces the index has read and found without the
// query. A piece kept past the mark is read, whatever it holds
// (CodeRabbit, 2026-12-12: a reply kept between two reads of the filter
// was in neither set, so its match was lost). And the filter names only the
// pieces it is asked of, never the rest of the store (Codex, 2026-12-12).
func TestSearchFilterSkipsOnlyWhatTheIndexRead(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	manyPieces(t, s, 10, map[int]bool{2: true})
	withIndex(t, s, "full")
	manyPieces(t, s, 12, map[int]bool{2: true, 10: true})
	all := allHashes(t, s)
	f := s.searchFilter("needle", all)
	if f == nil {
		t.Fatal("a full index gave no filter")
	}
	if !f.skips(all[5]) {
		t.Errorf("an indexed piece without the query is not skipped")
	}
	if f.skips(all[2]) {
		t.Errorf("an indexed piece holding the query is skipped")
	}
	for _, h := range all[len(all)-2:] {
		if f.skips(h) {
			t.Errorf("a piece kept past the mark is skipped")
		}
	}
	some := s.searchFilter("needle", all[4:7])
	if len(some.cannot) != 3 {
		t.Errorf("asked of 3 indexed pieces without the query, the filter names %d", len(some.cannot))
	}
}

// The filter reads the index's matches only within the session's span of
// pieces, never the rest of the store's (Codex, 2026-12-12: 50,000 matches
// elsewhere made a one-piece session's filter 660 times slower).
func TestSearchFilterReadsMatchesOnlyInTheSessionsSpan(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	hits := map[int]bool{}
	for i := range 30 {
		hits[i] = true // 30 matches before the session's pieces
	}
	hits[31] = true
	manyPieces(t, s, 40, hits)
	withIndex(t, s, "full")
	reads := 0
	s.indexMatchRead = func() { reads++ }
	all := allHashes(t, s)
	f := s.searchFilter("needle", all[30:34])
	if f == nil {
		t.Fatal("a full index gave no filter")
	}
	if reads != 1 {
		t.Errorf("the filter read %d matches, want the 1 in the session's span", reads)
	}
	if !f.skips(all[30]) || f.skips(all[31]) {
		t.Errorf("in the span: a piece without the query is read, or one with it is skipped")
	}
	reads = 0
	if g := s.searchFilter("needle", nil); g == nil || g.skips(all[0]) || reads != 0 {
		t.Errorf("a session with no pieces: filter %v, %d matches read", g, reads)
	}
}

// Close may be called twice and at once, and no feeder starts after it, so
// none outlives the handles (CodeRabbit, 2026-12-12).
func TestSearchIndexCloseTwiceAndNoStartAfter(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	s.StartSearchIndex(t.Logf)
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- s.Close() }()
	}
	for range 2 {
		if err := testwait.Recv(t, "Close", done); err != nil {
			t.Fatal(err)
		}
	}
	s2 := open(t, filepath.Join(t.TempDir(), "events.db"))
	s2.stopIndex()
	s2.StartSearchIndex(t.Logf)
	s2.mu.Lock()
	started := s2.idx != nil
	s2.mu.Unlock()
	if started {
		t.Errorf("a feeder started after the stop")
	}
}
