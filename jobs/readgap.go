package jobs

import (
	"slices"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// PageReader is what a turn's read gap needs of the record: the pages the
// turn read (changes.read) and the preview they are of. Control's store has
// both; a record without them gives no gap.
type PageReader interface {
	TurnPageReads(turn string) ([]event.Event, error)
	PreviewByID(workspace, id string) (event.Event, bool, error)
}

// ReadGapReader reads a turn's read gaps from the record, one for each
// workspace whose changes the turn read pages of: of the preview of it the
// turn read last, what no page it read whole held, and what it read with no
// diff. A workspace the turn read in full has none, and never hides the gap
// of another.
func ReadGapReader(rec PageReader) queue.ReadGapReader {
	return func(_, turn string) ([]*queue.ReadGap, error) {
		reads, err := rec.TurnPageReads(turn)
		if err != nil {
			return nil, err
		}
		type preview struct{ workspace, id string }
		var workspaces []string
		last := map[string]string{}
		pages := map[preview][]event.PageRead{}
		for _, e := range reads {
			if e.PageRead == nil {
				continue
			}
			if _, ok := last[e.Workspace]; !ok {
				workspaces = append(workspaces, e.Workspace)
			}
			last[e.Workspace] = e.PageRead.Preview
			k := preview{e.Workspace, e.PageRead.Preview}
			pages[k] = append(pages[k], *e.PageRead)
		}
		var gaps []*queue.ReadGap
		for _, ws := range workspaces {
			p, found, err := rec.PreviewByID(ws, last[ws])
			if err != nil {
				return nil, err
			}
			if !found || p.Previewed == nil {
				continue
			}
			g := readGap(p.Previewed, pages[preview{ws, last[ws]}])
			if g.Empty() {
				continue
			}
			g.Workspace = ws
			gaps = append(gaps, g)
		}
		return gaps, nil
	}
}

// readGap compares the pages read of preview p with p. A page counts as
// read when it was got whole, or when the parts of it got through call_api
// (bytes set) cover its whole reply. A file in no page read is unread; a
// read file with diff_left_out is read with no diff.
func readGap(p *event.Previewed, pages []event.PageRead) *queue.ReadGap {
	read := make([]bool, len(p.Files))
	mark := func(from, to int) {
		for i := max(from, 0); i < min(to, len(read)); i++ {
			read[i] = true
		}
	}
	type page struct{ from, to, bytes int }
	parts := map[page][][2]int{}
	stale := false
	for _, pg := range pages {
		stale = stale || pg.Stale
		if pg.Bytes == 0 {
			mark(pg.From, pg.To)
			continue
		}
		k := page{pg.From, pg.To, pg.Bytes}
		parts[k] = append(parts[k], [2]int{pg.ByteFrom, pg.ByteTo})
	}
	for k, ps := range parts {
		if covers(ps, k.bytes) {
			mark(k.from, k.to)
		}
	}
	g := &queue.ReadGap{Truncated: p.Truncated, Stale: stale}
	for i, f := range p.Files {
		switch {
		case !read[i]:
			g.Unread = append(g.Unread, f.Path)
		case f.DiffLeftOut:
			g.NoDiff = append(g.NoDiff, f.Path)
		}
	}
	return g
}

// covers says the byte ranges parts, each from its start up to its end,
// cover 0 up to n.
func covers(parts [][2]int, n int) bool {
	parts = slices.Clone(parts)
	slices.SortFunc(parts, func(a, b [2]int) int { return a[0] - b[0] })
	reach := 0
	for _, p := range parts {
		if p[0] > reach {
			return false
		}
		reach = max(reach, p[1])
	}
	return reach >= n
}
