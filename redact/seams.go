package redact

import (
	"regexp"
	"regexp/syntax"
	"strings"
	"sync"
)

// A seam is a place in a text where something the reader never sees was
// taken out: a terminal's colour or control sequence, removed from an agent's
// error output before it is read (run's cleanText). What stood there may
// have parted two words or joined them, so each seam is read as nothing or
// as a space, each by itself, and a byte is hidden when ErrorText hides it in
// at least one of those readings. Nothing else is hidden. There are 2^n such
// readings of n seams, and a text holds thousands, so no reading is made:
//
// Each seam is one byte, mark, in the text the rules read (marked), and
// every rule reads it as either reading. An expression is rewritten once,
// from its own syntax (seamForm): after each character it may skip a mark,
// and where it takes a space it takes a mark for one. A mark is no letter or
// digit, so \b, a row's end and every byte test see a border there, as a
// space gives. The hand-written parts read the marked text through seamText,
// which leaves the marks out and says where they stood. So every rule reads
// a border, a space and a word at a seam through the same rule, and no rule
// has a list of its own.

// mark stands for a seam in a marked text. No text ErrorTextAtSeams gets
// holds one: cleanText takes every control character out, NUL with them.
const mark = '\x00'

// marked is s with mark at each of seams, places in s in order.
func marked(s string, seams []int) string {
	var b strings.Builder
	b.Grow(len(s) + len(seams))
	last := 0
	for _, p := range seams {
		if p < last || p > len(s) {
			continue
		}
		b.WriteString(s[last:p])
		b.WriteByte(mark)
		last = p
	}
	b.WriteString(s[last:])
	return b.String()
}

// findAtSeams is what ErrorText hides of s, which seams (places in s, in
// order) mark: its parts, merged, as places in s.
func findAtSeams(s string, seams []int, known ...string) spans {
	if len(seams) == 0 || strings.IndexByte(s, mark) >= 0 {
		// A NUL in s would read as a seam: such a text is read as it is.
		return find(s, how{rest: rest, errorText: true}, known...).merged()
	}
	m := marked(s, seams)
	sp := find(m, how{rest: rest, errorText: true, marked: true}, known...).merged()
	before := make([]int, len(m)+1) // before[i] is how many marks stand before m[i]
	for i := 0; i < len(m); i++ {
		before[i+1] = before[i]
		if m[i] == mark {
			before[i+1]++
		}
	}
	out := sp[:0]
	for _, p := range sp {
		if i, j := p[0]-before[p[0]], p[1]-before[p[1]]; i < j {
			out = append(out, [2]int{i, j})
		}
	}
	return out.merged()
}

// seamText is a marked text read with its marks left out: s, and for each place
// in s whether a mark stood there (seam) and where it is in the marked text
// (at). A text with no mark is its own plain text, with nil for both.
type seamText struct {
	s    string
	seam []bool // len(s)+1
	at   []int  // len(s)+1
}

// unmark is m as plain text.
func unmark(m string) seamText {
	if strings.IndexByte(m, mark) < 0 {
		return seamText{s: m}
	}
	var b strings.Builder
	b.Grow(len(m))
	p := seamText{seam: make([]bool, 0, len(m)+1), at: make([]int, 0, len(m)+1)}
	seam := false
	for i := 0; i < len(m); i++ {
		if m[i] == mark {
			seam = true
			continue
		}
		b.WriteByte(m[i])
		p.seam = append(p.seam, seam)
		p.at = append(p.at, i)
		seam = false
	}
	p.seam = append(p.seam, seam)
	p.at = append(p.at, len(m))
	p.s = b.String()
	return p
}

// seamAt says a mark stood at i, before p.s[i].
func (p seamText) seamAt(i int) bool { return p.seam != nil && p.seam[i] }

// back is the place in the marked text of p.s[i:j].
func (p seamText) back(i, j int) (int, int) {
	if p.at == nil {
		return i, j
	}
	return p.at[i], p.at[j]
}

// adder is add for places in p.s, given as places in the marked text.
func (p seamText) adder(add func(i, j int)) func(i, j int) {
	if p.at == nil {
		return add
	}
	return func(i, j int) { add(p.back(i, j)) }
}

// wordBreak says a word of letters and digits does not run on over i in p:
// an end of the text, a seam, or a byte on either side that is no letter or
// digit. A value known as a whole word ends only at one.
func (p seamText) wordBreak(i int) bool {
	return i == 0 || i == len(p.s) || p.seamAt(i) || !wordByte(p.s[i-1]) || !wordByte(p.s[i])
}

// unmarked is s with no mark.
func unmarked(s string) string {
	if strings.IndexByte(s, mark) < 0 {
		return s
	}
	return strings.ReplaceAll(s, string(mark), "")
}

// seamForms are the seam forms of the expressions read so far.
var seamForms sync.Map // *regexp.Regexp -> *regexp.Regexp

// seamOf is re, or in a marked text its seam form.
func seamOf(re *regexp.Regexp, isMarked bool) *regexp.Regexp {
	if !isMarked {
		return re
	}
	if f, ok := seamForms.Load(re); ok {
		return f.(*regexp.Regexp)
	}
	f, _ := seamForms.LoadOrStore(re, seamForm(re))
	return f.(*regexp.Regexp)
}

// seamForm is re as it reads a marked text: after each character it may
// skip a mark (the seam read as nothing), a class or a literal that takes a
// space takes a mark too (read as a space), and no other class takes one.
// After the start of a line or of the text a mark may be skipped too. The
// groups are re's. A \b counts a mark as no word byte, as a space; it
// stands only before a rule's first character, where a mark next to it is
// read as a space.
func seamForm(re *regexp.Regexp) *regexp.Regexp {
	t, err := syntax.Parse(re.String(), syntax.Perl)
	if err != nil {
		panic("redact: an expression does not parse again: " + err.Error())
	}
	return regexp.MustCompile(seamTree(t).String())
}

func seamTree(t *syntax.Regexp) *syntax.Regexp {
	skip := &syntax.Regexp{Op: syntax.OpQuest, Sub: []*syntax.Regexp{{Op: syntax.OpLiteral, Rune: []rune{mark}}}}
	then := func(a *syntax.Regexp) *syntax.Regexp {
		return &syntax.Regexp{Op: syntax.OpConcat, Sub: []*syntax.Regexp{a, skip}}
	}
	switch t.Op {
	case syntax.OpLiteral:
		var subs []*syntax.Regexp
		for _, r := range t.Rune {
			if r == ' ' {
				subs = append(subs, then(seamClass([]rune{' ', ' '})))
			} else {
				subs = append(subs, then(&syntax.Regexp{Op: syntax.OpLiteral, Rune: []rune{r}, Flags: t.Flags}))
			}
		}
		if len(subs) == 1 {
			return subs[0]
		}
		return &syntax.Regexp{Op: syntax.OpConcat, Sub: subs}
	case syntax.OpCharClass:
		return then(seamClass(t.Rune))
	case syntax.OpAnyCharNotNL:
		return then(seamClass([]rune{0, '\n' - 1, '\n' + 1, 0x10ffff}))
	case syntax.OpAnyChar:
		return then(seamClass([]rune{0, 0x10ffff}))
	case syntax.OpBeginLine, syntax.OpBeginText:
		return then(t)
	}
	for i, sub := range t.Sub {
		t.Sub[i] = seamTree(sub)
	}
	return t
}

// seamClass is the class of ranges (pairs, in order) with no mark, and with
// one when it takes a space.
func seamClass(ranges []rune) *syntax.Regexp {
	var out []rune
	space := false
	for i := 0; i < len(ranges); i += 2 {
		lo, hi := ranges[i], ranges[i+1]
		if lo <= ' ' && ' ' <= hi {
			space = true
		}
		if lo == mark {
			lo++
		}
		if lo <= hi {
			out = append(out, lo, hi)
		}
	}
	switch {
	case space && len(out) > 0 && out[0] == mark+1:
		out[0] = mark // one range, as the syntax writes it
	case space:
		out = append([]rune{mark, mark}, out...)
	}
	return &syntax.Regexp{Op: syntax.OpCharClass, Rune: out}
}
