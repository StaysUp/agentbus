package store

import (
	"regexp"
	"strings"
)

// The markdown a first message's title drops. A line's own marks come first:
// quote marks, then a heading's hashes or a list mark, then a task box. Then,
// anywhere in the line, an image or a link keeps its label, an autolink its
// address, and bold, strike and code marks go. A single * or _ stays, since it
// is as often a glob or a snake_case name as emphasis.
var (
	titleQuote   = regexp.MustCompile(`^(?:>\s*)+`)
	titleLead    = regexp.MustCompile(`^(?:#{1,6}(?:\s+|$)|[-*+]\s+|\d{1,9}[.)]\s+)`)
	titleTask    = regexp.MustCompile(`^\[[ xX]\]\s+`)
	titleLink    = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	titleAuto    = regexp.MustCompile(`<((?:https?|mailto):[^>\s]*)>`)
	titleMarks   = strings.NewReplacer("**", "", "__", "", "~~", "", "`", "")
	titleFence   = regexp.MustCompile("^(?:```|~~~)")
	titleClosing = regexp.MustCompile(`\s+#+$`)
)

// plainTitle is the title a first message gives: its first line with text
// once its markdown is dropped, as one line. A code fence's line is not text.
// A message with no such line, only marks, gives "" and the caller keeps the
// message's own words.
func plainTitle(text string) string {
	for _, line := range strings.FieldsFunc(text, func(r rune) bool {
		return r == '\n' || r == '\r' || r == '\u2028' || r == '\u2029' || r == '\u0085'
	}) {
		line = strings.TrimSpace(line)
		if titleFence.MatchString(line) {
			continue
		}
		line = titleQuote.ReplaceAllString(line, "")
		line = titleLead.ReplaceAllString(line, "")
		line = titleTask.ReplaceAllString(line, "")
		line = titleClosing.ReplaceAllString(line, "")
		line = titleLink.ReplaceAllString(line, "$1")
		line = titleAuto.ReplaceAllString(line, "$1")
		line = titleMarks.Replace(line)
		if line = oneLine(line); strings.Trim(line, "-*_=#> ") != "" {
			return line
		}
	}
	return ""
}
