// Package redact hides, in what AgentBus records, the credentials AgentBus
// handles or issues. It is the one redactor of the module, and it imports
// nothing of the module, so every package may use it.
//
// It knows a credential by its value (known.go): every credential this process
// handled -- a header a gateway sent or got, a token or key a turn was given --
// is remembered, in memory only, and hidden in the vendor and tool text it
// records: events and kept request and reply bodies, and its run logs and what
// a runner sends control. AgentBus's own keys and tokens are known by their
// prefix too (ownShape). JSON is matched on its decoded strings, and any text
// also with its JSON escapes decoded (escapes.go), as it may be JSON or hold
// some. An exact value never matches ordinary text, so this is safe in the
// conversation too.
//
// Nothing is guessed. What an agent or a tool prints itself is recorded as it
// prints it, a secret AgentBus never handled included (decided 2026-12-30: the
// rules that knew a secret by its look could never find them all, and hid
// ordinary text). A file a turn writes is the person's own and is not changed.
package redact

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Marker replaces a credential. Fixed wording: the rest of the text stays as
// it was.
const Marker = "[hidden]"

// ownShape is AgentBus's own credentials by their prefix: turns (abq_),
// enrollment (abe_), a runner's turn (abr_), a turn's own (abt_), a turn's
// stand-in credential (abs_), a listing of models (abm_), and the person's API
// keys (abp_, every key made since 0.6.15). A key that was an older install's
// main token has no prefix: 64 hex digits look like a SHA-256, so only its
// value finds it (known.go). Known hides them (match.go), so every process
// hides every AgentBus credential in everything it records, one it never
// handled included: an API key a Direct agent made reaches a runner's record inside
// the agent's tool output, and only control knew its value (found in
// review, 2026-12-09).
//
// Glued to the text before it, by an underscore, an escape or a colour code, a
// key starts at no word boundary, and a name such as mean_abs_error_v2 has the
// same look. There a prefix counts only with what every AgentBus credential
// starts with: 64 hex digits, or a runner's id in a turn's token
// (abr_run_<id>.<attempt>.<number>.<sum>, jobs/tokens.go).
var ownShape = regexp.MustCompile(`\bab[eoqrstmp]_[A-Za-z0-9._-]{16,}|ab[eoqrstmp]_(?:[0-9a-f]{64}|run_[0-9a-f]{16}\.)[A-Za-z0-9._-]*`)

// mayHoldOwn says s may hold an ownShape: the start of one's prefix is in it.
// Every text passes here and few hold one, and this look costs far less than
// the expression.
func mayHoldOwn(s string) bool {
	for {
		i := strings.Index(s, "ab")
		if i < 0 || i+4 > len(s) {
			return false
		}
		if s[i+3] == '_' {
			return true
		}
		s = s[i+1:]
	}
}

// escapeAt is the escape s starts with, one that may write a space, a tab or
// a line break, or "": \n, \r, \t, \f and \v in JSON and in Go's %q,
// \uXXXX in JSON, and %XX in a URL. spaceEscape says which of them really
// write one.
func escapeAt(s string) string {
	switch {
	case len(s) >= 2 && s[0] == '\\' && strings.IndexByte("nrtfv", s[1]) >= 0:
		return s[:2]
	case len(s) >= 6 && s[0] == '\\' && s[1] == 'u' && isHex(s[2]) && isHex(s[3]) && isHex(s[4]) && isHex(s[5]):
		return s[:6]
	case len(s) >= 3 && s[0] == '%' && isHex(s[1]) && isHex(s[2]):
		return s[:3]
	}
	return ""
}

// spaceEscape is the white space the escape e writes, and 0 when it writes
// none. A line break stays one (\n and \r, written as \u000a or %0D too); any
// other white space is a space. \n, \r, \t, \f and \v always write one; for
// \uXXXX and %XX unicode.IsSpace decides, so \u000a, \u00a0 and %0A count and
// \u201c and %2F do not.
func spaceEscape(e string) byte {
	var c rune
	switch {
	case e == `\n`:
		c = '\n'
	case e == `\r`:
		c = '\r'
	case len(e) == 2:
		c = ' '
	default:
		hex := e[1:] // %XX
		if e[0] == '\\' {
			hex = e[2:] // \uXXXX
		}
		n, _ := strconv.ParseUint(hex, 16, 32)
		c = rune(n)
	}
	switch {
	case c == '\n' || c == '\r':
		return byte(c)
	case unicode.IsSpace(c):
		return ' '
	}
	return 0
}

// readings is the ways a value known by where it starts is looked for in s, n
// of them: s as it is, and, where s holds one, with every escape that writes
// white space as that white space (spaceEscape), made as long as the escape
// with spaces, so a part found there is the same part of s. A key that began a
// line follows a letter or a digit where the line break is written as an
// escape; the second reading finds it, as the same text unquoted does. Every
// string of a kept body comes through here, so it is one pass over the bytes,
// and a text with no such escape has one reading and nothing on the heap.
func readings(s string) (texts [2]string, n int) {
	texts[0], n = s, 1
	var spaced []byte // s with those escapes written, made at the first one
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' && s[i] != '%' {
			continue
		}
		e := escapeAt(s[i:])
		if e == "" {
			continue
		}
		if c := spaceEscape(e); c != 0 {
			if spaced == nil {
				spaced = []byte(s)
			}
			spaced[i] = c
			for k := i + 1; k < i+len(e); k++ {
				spaced[k] = ' '
			}
		}
		i += len(e) - 1
	}
	if spaced != nil {
		texts[1], n = string(spaced), 2
	}
	return texts, n
}

// String is s with every credential this process handled (Known) and each of
// known replaced by Marker. All are matched on s as it is and replaced in one
// pass, so none hides less because another went first. known are values the
// caller knows are secret; one shorter than 6 bytes is not looked for, as it
// would hide ordinary words. String of its own result is that result.
func String(s string, known ...string) string {
	return stringSpans(s, known).apply(s)
}

// StringWithout removes matches for omit and hides credentials found both
// before and after those matches are removed. The spans are combined before
// substitution so a partial match in one reading cannot mask a whole match
// in the other.
func StringWithout(s string, omit *regexp.Regexp, known ...string) string {
	cuts := omit.FindAllStringIndex(s, -1)
	if len(cuts) == 0 {
		return String(s, known...)
	}

	var clean strings.Builder
	clean.Grow(len(s))
	offsets := make([]int, len(s)+1)
	last, removed := 0, 0
	for _, cut := range cuts {
		clean.WriteString(s[last:cut[0]])
		for i := last; i < cut[0]; i++ {
			offsets[i] = i - removed
		}
		for i := cut[0]; i < cut[1]; i++ {
			offsets[i] = clean.Len()
		}
		last = cut[1]
		removed += cut[1] - cut[0]
	}
	clean.WriteString(s[last:])
	for i := last; i <= len(s); i++ {
		offsets[i] = i - removed
	}

	text := clean.String()
	sp := stringSpans(text, known)
	for _, match := range stringSpans(s, known) {
		sp.add(offsets[match[0]], offsets[match[1]])
	}
	return sp.apply(text)
}

func stringSpans(s string, known []string) spans {
	var sp spans
	Known.replacer().find(s, sp.add)
	if len(known) > 0 {
		nested(s, true, func(text string, add func(i, j int)) {
			for _, k := range known {
				if len(k) < 6 {
					continue
				}
				// Every place, those that overlap too: one JSON's own quote
				// cuts is left out later (placed).
				for off := 0; ; off++ {
					i := strings.Index(text[off:], k)
					if i < 0 {
						break
					}
					off += i
					add(off, off+len(k))
				}
			}
		}, sp.add)
	}
	return sp
}

// Cut is s cut to at most n bytes, then " (cut)", when it is longer; else s.
// The cut ends at white space, never inside a word, so no part of a key is
// kept: a part would not equal its known value.
func Cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	if i := strings.LastIndexFunc(s, unicode.IsSpace); i >= 0 {
		s = s[:i]
	} else {
		s = ""
	}
	return strings.TrimRightFunc(strings.ToValidUTF8(s, ""), unicode.IsSpace) + " (cut)"
}

// CutStart is s, the end of a longer text, with its first word dropped when
// cut says the start was cut inside it: that word may be the end of a key.
func CutStart(s string, cut bool) string {
	if !cut {
		return s
	}
	i := strings.IndexFunc(s, unicode.IsSpace)
	if i < 0 {
		return ""
	}
	return s[i:]
}
