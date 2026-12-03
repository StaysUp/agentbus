package workspace

// A matchRun is a stretch of equal lines starting at offsets a and b.
type matchRun struct {
	a, b, length int
	next         *matchRun
}

// sparseMatches finds a shortest edit script with Myers' algorithm when the
// LCS table is too large. It searches from the end so each new run points to
// the next one in file order. Returning nil leaves the whole middle changed.
func sparseMatches(a, b []string) *matchRun {
	// At depth d there are d+1 diagonals. Through 128 edits we visit at
	// most 8,385 of them, saving at most one run per visit. Long runs also
	// draw from the line-comparison budget.
	const maxEdits = 128
	if len(a)-len(b) > maxEdits || len(b)-len(a) > maxEdits {
		return nil
	}
	type path struct {
		x    int // lines consumed from the end of a
		runs *matchRun
	}
	var frontier [2*maxEdits + 3]path
	comparisons := maxCells
	for d := 0; d <= maxEdits; d++ {
		for k := -d; k <= d; k += 2 {
			// Diagonal k has consumed x lines of a and x-k of b. Take
			// the edit that reaches furthest, then keep every equal line.
			i := maxEdits + 1 + k
			var p path
			if k == -d || (k != d && frontier[i-1].x < frontier[i+1].x) {
				p = frontier[i+1]
			} else {
				p = frontier[i-1]
				p.x++
			}
			start, y := p.x, p.x-k
			for p.x < len(a) && y < len(b) {
				if comparisons == 0 {
					return nil
				}
				comparisons--
				if a[len(a)-1-p.x] != b[len(b)-1-y] {
					break
				}
				p.x++
				y++
			}
			if p.x > start {
				p.runs = &matchRun{len(a) - p.x, len(b) - y, p.x - start, p.runs}
			}
			if p.x == len(a) && y == len(b) {
				return p.runs
			}
			frontier[i] = p
		}
	}
	return nil
}
