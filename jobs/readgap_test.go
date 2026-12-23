package jobs

import (
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/store"
)

// Control's store is the record a read gap is read from.
var _ PageReader = (*store.Store)(nil)

// readGap against a model of it, on random previews and random reads: a
// file is read when a page got whole holds it, or when the cut parts of one
// page, which may overlap, come in any order and repeat, cover every byte
// of that page's reply. Read files with no diff are listed apart; the rest
// of the read files are not listed at all.
func TestReadGapMatchesAByteModel(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(1, 2))
	for range 2000 {
		n := r.IntN(12)
		p := &event.Previewed{Truncated: r.IntN(4) == 0}
		for i := range n {
			p.Files = append(p.Files, event.PreviewedFile{Path: string(rune('a' + i)), DiffLeftOut: r.IntN(3) == 0})
		}
		want, wantStale := make([]bool, n), false
		var pages []event.PageRead
		type page struct{ from, to, size int }
		bytesOf := map[page][]bool{}
		for range r.IntN(5) {
			from := r.IntN(n + 1)
			to := from + r.IntN(n-from+1)
			if r.IntN(2) == 0 {
				pages = append(pages, event.PageRead{From: from, To: to, Stale: r.IntN(8) == 0})
				for i := from; i < to; i++ {
					want[i] = true
				}
				continue
			}
			size := 1 + r.IntN(40)
			k := page{from, to, size}
			if bytesOf[k] == nil {
				bytesOf[k] = make([]bool, size)
			}
			got := bytesOf[k]
			for range r.IntN(5) {
				a := r.IntN(size)
				b := a + 1 + r.IntN(size-a)
				pages = append(pages, event.PageRead{From: from, To: to, Bytes: size, ByteFrom: a, ByteTo: b, Stale: r.IntN(8) == 0})
				for i := a; i < b; i++ {
					got[i] = true
				}
			}
			if !slices.Contains(got, false) {
				for i := from; i < to; i++ {
					want[i] = true
				}
			}
		}
		wantStale = slices.ContainsFunc(pages, func(pg event.PageRead) bool { return pg.Stale })
		r.Shuffle(len(pages), func(i, j int) { pages[i], pages[j] = pages[j], pages[i] })
		var unread, noDiff []string
		for i, f := range p.Files {
			switch {
			case !want[i]:
				unread = append(unread, f.Path)
			case f.DiffLeftOut:
				noDiff = append(noDiff, f.Path)
			}
		}
		g := readGap(p, pages)
		if !slices.Equal(g.Unread, unread) || !slices.Equal(g.NoDiff, noDiff) || g.Truncated != p.Truncated || g.Stale != wantStale {
			t.Fatalf("pages %+v of %+v: got %+v, want unread %v, no diff %v", pages, p, g, unread, noDiff)
		}
	}
}

// pageRecord is a record of one turn's page reads and the previews by id.
type pageRecord struct {
	reads    []event.Event
	previews map[string]event.Event
}

func (r pageRecord) TurnPageReads(string) ([]event.Event, error) { return r.reads, nil }

func (r pageRecord) PreviewByID(workspace, id string) (event.Event, bool, error) {
	e, ok := r.previews[id]
	return e, ok && e.Workspace == workspace, nil
}

// A turn that reads several workspaces has a gap for each one it did not
// read in full, by the preview of it it read last, however the reads mix
// (CodeRabbit on #529: a full read of B hid the unread files of A).
func TestReadGapsOfEachWorkspace(t *testing.T) {
	t.Parallel()
	preview := func(ws string, paths ...string) event.Event {
		p := &event.Previewed{Count: len(paths)}
		for _, f := range paths {
			p.Files = append(p.Files, event.PreviewedFile{Path: f})
		}
		return event.Event{Workspace: ws, Previewed: p}
	}
	read := func(ws, id string, from, to int) event.Event {
		return event.Event{Workspace: ws, PageRead: &event.PageRead{Preview: id, From: from, To: to}}
	}
	rec := pageRecord{
		previews: map[string]event.Event{
			"a1": preview("A", "a1.go", "a2.go"),
			"b1": preview("B", "b1.go", "b2.go"),
			"b2": preview("B", "b1.go"),
			"c1": preview("C", "c1.go", "c2.go"),
		},
		// B's older preview was read in part, then its newer one in full. C
		// was read before and after B.
		reads: []event.Event{read("A", "a1", 1, 2), read("C", "c1", 1, 1), read("B", "b1", 0, 1), read("B", "b2", 0, 1), read("C", "c1", 0, 1)},
	}
	gaps, err := ReadGapReader(rec)("s", "t")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, g := range gaps {
		got[g.Workspace] = g.Unread
	}
	if want := map[string][]string{"A": {"a1.go"}, "C": {"c2.go"}}; !maps.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("unread %v, want %v", got, want)
	}
}
