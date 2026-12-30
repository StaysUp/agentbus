package redact

import (
	"regexp"
	"regexp/syntax"
	"sort"
)

// A seam is a place in a text where something the reader never sees was
// taken out: a terminal's colour or control sequence, removed from an
// agent's error output before it is read (run's cleanText). The text is read
// as the terminal shows it, with every sequence removed, so a key a sequence
// split is whole there. But a sequence also stood between the key and the
// word next to it, and once it is gone they read as one word, which a row's
// border (its \b, its (?:\b|_), the AWS row's wordEnd) refuses:
// "bad\x1b[0mghp_..." reads "badghp_...", and "AKIA\x1b[31m<16>\x1b[0msuffix"
// reads "AKIA<16>suffix". So at a seam a row counts with no border at all:
// its border-free form (Shape.free) counts wherever it matches with a seam
// inside the match or against either end of it. Elsewhere the borders hold
// as they do in any text.

// borderFree is re with every border taken out: each \b, and each
// alternation one of whose branches is a \b, such as (?:\b|_), is made
// empty. It is read off the expression itself, so a new row has its
// border-free form without anybody writing one. nil when re has no border:
// such a row matches anywhere already.
func borderFree(re *regexp.Regexp) *regexp.Regexp {
	t, err := syntax.Parse(re.String(), syntax.Perl)
	if err != nil {
		panic("redact: a row's expression does not parse again: " + err.Error())
	}
	if !dropBorders(t) {
		return nil
	}
	return regexp.MustCompile(t.String())
}

// dropBorders makes each border in t empty, in place, and says whether it
// found one.
func dropBorders(t *syntax.Regexp) bool {
	empty := func(t *syntax.Regexp) { *t = syntax.Regexp{Op: syntax.OpEmptyMatch} }
	switch t.Op {
	case syntax.OpWordBoundary:
		empty(t)
		return true
	case syntax.OpAlternate:
		for _, sub := range t.Sub {
			if sub.Op == syntax.OpWordBoundary {
				empty(t)
				return true
			}
		}
	}
	found := false
	for _, sub := range t.Sub {
		found = dropBorders(sub) || found
	}
	if found && t.Op == syntax.OpConcat {
		// An empty piece left in a concatenation would hide the literal
		// prefix the expression skips to.
		subs := t.Sub[:0]
		for _, sub := range t.Sub {
			if sub.Op != syntax.OpEmptyMatch {
				subs = append(subs, sub)
			}
		}
		t.Sub = subs
	}
	return found
}

// bounded says re's matches have a longest length: no * or +, and no
// repeat without a maximum. Such a row's border-free form is read from
// every start (allStarts), as one match of fixed length can cover the start
// of the next (AKIA then AKIA<16>); that costs the text times that length.
// An open-ended row's match runs on over any match that starts inside it.
func bounded(re *regexp.Regexp) bool {
	t, err := syntax.Parse(re.String(), syntax.Perl)
	if err != nil {
		return false
	}
	var ok func(t *syntax.Regexp) bool
	ok = func(t *syntax.Regexp) bool {
		switch t.Op {
		case syntax.OpStar, syntax.OpPlus:
			return false
		case syntax.OpRepeat:
			if t.Max < 0 {
				return false
			}
		}
		for _, sub := range t.Sub {
			if !ok(sub) {
				return false
			}
		}
		return true
	}
	return ok(t)
}

// atSeam says a seam of seams (in order) lies in [i, j], its ends included.
func atSeam(seams []int, i, j int) bool {
	k := sort.SearchInts(seams, i)
	return k < len(seams) && seams[k] <= j
}

// seamSpans calls add with each match of a row's border-free form in s that
// a seam touches (atSeam).
func seamSpans(s string, seams []int, add func(i, j int)) {
	for _, sh := range Shapes {
		if sh.free == nil || !sh.mayMatch(s) {
			continue
		}
		keep := func(i, j int) {
			if atSeam(seams, i, j) {
				add(i, j)
			}
		}
		switch {
		case sh.re == jwt:
			jwtSpans(sh.free, s, keep)
		case sh.freeBounded:
			for _, m := range allStarts(sh.free, s) {
				keep(m[0], m[1])
			}
		default:
			for _, m := range sh.free.FindAllStringIndex(s, -1) {
				keep(m[0], m[1])
			}
		}
	}
}
