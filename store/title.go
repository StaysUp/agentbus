package store

import (
	"regexp"
	"strings"
)

// The markdown a first message's title drops. A line's own marks come first:
// quote marks, then a heading's hashes or a list mark, then a task box; a
// heading also drops its closing hashes. Then, outside code spans, an image or
// a link keeps its label, an autolink its address, and bold and strike marks
// go when they open and close a run of text. A code span keeps its text as
// written. A single * or _ stays, since it is as often a glob or a snake_case
// name as emphasis, and so does a __ inside a word, as in foo__bar.
var (
	titleQuote   = regexp.MustCompile(`^(?:>\s*)+`)
	titleLead    = regexp.MustCompile(`^(?:#{1,6}(?:\s+|$)|[-*+]\s+|\d{1,9}[.)]\s+)`)
	titleTask    = regexp.MustCompile(`^\[[ xX]\]\s+`)
	titleFence   = regexp.MustCompile("^(?:`{3,}[^`]*|~{3,}.*)$")
	titleClosing = regexp.MustCompile(`\s+#+$`)
	titleCode    = regexp.MustCompile("```(.+?)```|``(.+?)``|`([^`]+)`")
	titleLink    = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	titleAuto    = regexp.MustCompile(`<((?:https?|mailto):[^>\s]*)>`)
	titleBold    = regexp.MustCompile(`\*\*(\S|\S.*?\S)\*\*`)
	titleUnder   = regexp.MustCompile(`(^|[^\pL\pN_])__(\S|\S.*?\S)__($|[^\pL\pN_])`)
	titleStrike  = regexp.MustCompile(`~~(\S|\S.*?\S)~~`)
)

// plainTitle is the title a first message gives: its first line with text
// once its markdown is dropped, as one line. A code fence's line is not text,
// in a quote or a list too. A message with no such line, only marks, gives ""
// and the caller keeps the message's own words.
func plainTitle(text string) string {
	for _, line := range strings.FieldsFunc(text, func(r rune) bool {
		return r == '\n' || r == '\r' || r == '\u2028' || r == '\u2029' || r == '\u0085'
	}) {
		line = titleQuote.ReplaceAllString(strings.TrimSpace(line), "")
		lead := titleLead.FindString(line)
		line = titleTask.ReplaceAllString(line[len(lead):], "")
		if titleFence.MatchString(line) {
			continue
		}
		if strings.HasPrefix(lead, "#") {
			line = titleClosing.ReplaceAllString(line, "")
		}
		if line = oneLine(titleInline(line)); strings.Trim(line, "-*_=#> ") != "" {
			return line
		}
	}
	return ""
}

// titleInline drops a line's inline marks, keeping each code span's text as
// it is written.
func titleInline(line string) string {
	var b strings.Builder
	last := 0
	for _, m := range titleCode.FindAllStringSubmatchIndex(line, -1) {
		b.WriteString(titleMarks(line[last:m[0]]))
		for g := 2; g < len(m); g += 2 {
			if m[g] >= 0 {
				b.WriteString(line[m[g]:m[g+1]])
				break
			}
		}
		last = m[1]
	}
	b.WriteString(titleMarks(line[last:]))
	return b.String()
}

// titleMarks drops the links, autolinks, bold and strike marks of text outside
// code spans.
func titleMarks(text string) string {
	text = titleLink.ReplaceAllString(text, "$1")
	text = titleAuto.ReplaceAllString(text, "$1")
	text = titleBold.ReplaceAllString(text, "$1")
	// Twice, since one match takes the space a next run of __ starts after.
	text = titleUnder.ReplaceAllString(titleUnder.ReplaceAllString(text, "$1$2$3"), "$1$2$3")
	return titleStrike.ReplaceAllString(text, "$1")
}
