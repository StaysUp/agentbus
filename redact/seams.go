package redact

import "strings"

// A seam is a place in a text where something the reader never sees was
// taken out: a terminal's colour or control sequence, removed from an agent's
// error output before it is read (run's cleanText). What stood there may have
// parted two words or joined them. ErrorText's rules know nothing of seams;
// they read whole texts made from this one:
//
//   - the text with nothing at each seam, and the text with a space at each;
//   - each word with two seams or more inside it, alone, in every mix of the
//     two. A mix that says a secret comes next, as a flag, a name or a scheme
//     does, is read with what follows it.
//
// What any reading hides is hidden. A secret that shows only when two words
// are read in different ways, a name split by a code and a value glued to a
// word by another, is not found, nor is a value known only by the name beside it
// (RememberPair) in a word read alone. SECURITY.md says so. A word with a seam inside it is hidden
// whole when any part of it is, so no reading leaves half a value; one with
// more than maxMixed seams inside is hidden unread.

// maxMixed is the most seams inside a word whose mixes are read: 2^6 short
// texts at most.
const maxMixed = 6

// afterMix stands after a mix, to see if the mix says a secret comes next.
// maxAfter is how much of the text is then read after it.
const (
	afterMix = " 0value0"
	maxAfter = 256
)

// findAtSeams is what ErrorTextAtSeams hides of s, whose seams are places in
// it, in order.
func findAtSeams(s string, seams []int, known ...string) spans {
	h := how{rest: rest, errorText: true}
	sp := find(s, h, known...)
	if len(seams) == 0 {
		return sp.merged()
	}
	spaced, from := withSpaces(s, seams)
	for _, p := range find(spaced, h, known...).merged() {
		sp.add(from[p[0]], from[p[1]-1]+1)
	}
	words := seamWords(s, seams)
	for _, w := range words {
		if len(w.seams) > maxMixed {
			sp.add(w.from, w.to)
			continue
		}
		// Mix 0 and the last are the two readings above.
		for mix := 1; mix < 1<<len(w.seams)-1; mix++ {
			var at []int
			for k, p := range w.seams {
				if mix>>k&1 == 1 {
					at = append(at, p-w.from)
				}
			}
			text, _ := withSpaces(s[w.from:w.to], at)
			after := false
			for _, p := range find(text+afterMix, h, known...) {
				if p[0] < len(text) {
					sp.add(w.from, w.to)
				}
				after = after || p[1] > len(text)
			}
			if !after {
				continue
			}
			end := min(w.to+maxAfter, len(s))
			for _, p := range find(text+s[w.to:end], h, known...) {
				i, j := w.to+max(p[0]-len(text), 0), w.to+p[1]-len(text)
				if j == end {
					j = len(s) // it runs on
				}
				if i < j {
					sp.add(i, j)
				}
			}
		}
	}
	return whole(sp.merged(), words)
}

// withSpaces is s with a space at each of seams, and for each byte of it the
// place in s it came from; a space's is that of the byte after it.
func withSpaces(s string, seams []int) (string, []int) {
	var b strings.Builder
	b.Grow(len(s) + len(seams))
	from := make([]int, 0, len(s)+len(seams))
	for i := 0; i <= len(s); i++ {
		for len(seams) > 0 && seams[0] <= i {
			b.WriteByte(' ')
			from = append(from, i)
			seams = seams[1:]
		}
		if i < len(s) {
			b.WriteByte(s[i])
			from = append(from, i)
		}
	}
	return b.String(), from
}

// seamWord is a word of a text, a run with no white space, that has seams
// inside it, not at its ends.
type seamWord struct {
	from, to int
	seams    []int
}

// seamWords are the words of s with a seam inside, in order.
func seamWords(s string, seams []int) []seamWord {
	var out []seamWord
	for _, p := range seams {
		if p <= 0 || p >= len(s) || blankAt(s, p-1) || blankAt(s, p) {
			continue
		}
		if n := len(out); n > 0 && p < out[n-1].to {
			out[n-1].seams = append(out[n-1].seams, p)
			continue
		}
		w := seamWord{from: p, to: p, seams: []int{p}}
		for w.from > 0 && !blankAt(s, w.from-1) {
			w.from--
		}
		for w.to < len(s) && !blankAt(s, w.to) {
			w.to++
		}
		out = append(out, w)
	}
	return out
}

func blankAt(s string, i int) bool { return strings.IndexByte(" \t\n\r\f\v", s[i]) >= 0 }

// whole is sp, merged and in order, with each of words it touches added whole.
func whole(sp spans, words []seamWord) spans {
	out := append(spans(nil), sp...)
	i := 0
	for _, w := range words {
		for i < len(sp) && sp[i][1] <= w.from {
			i++
		}
		if i < len(sp) && sp[i][0] < w.to {
			out.add(w.from, w.to)
		}
	}
	return out.merged()
}
