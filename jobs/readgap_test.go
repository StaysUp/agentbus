package jobs

import (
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
