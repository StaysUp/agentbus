package run

// An agent's last error lines, for its turn's run.ended when it exits
// with an error: what it wrote to stderr, bounded, with anything shaped
// like a secret hidden by package redact. Without it the record says only
// "failed", and the reason sits in the runner's own log
// (logs/runs/<session>.log).

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/redact"
)

// Bounds of an error tail.
const (
	// ErrorTailKept is how much of a child's stderr is held while it runs:
	// its last bytes.
	ErrorTailKept = 8 << 10
	// ErrorTailLines and ErrorTailMax bound what goes on run.ended.
	ErrorTailLines = 20
	ErrorTailMax   = 2 << 10
)

// errorTail is the last lines of b, a child's stderr, as run.ended
// holds them: at most ErrorTailLines lines and ErrorTailMax bytes, the end
// kept, as errorLines cleans them. Empty when b holds no text.
func errorTail(b []byte, cut bool, hide ...string) string {
	lines := errorLines(b, cut, hide...)
	if len(lines) > ErrorTailLines {
		lines = lines[len(lines)-ErrorTailLines:]
	}
	out := strings.Join(lines, "\n")
	if len(out) > ErrorTailMax {
		out = out[len(out)-ErrorTailMax:]
		// Start at a whole line, or at least a whole character.
		if i := strings.IndexByte(out, '\n'); i >= 0 && i < len(out)-1 {
			out = out[i+1:]
		}
		out = strings.ToValidUTF8(out, "")
	}
	return out
}

// tailWith is tail with line, the agent's own error line, as its last one when it
// does not hold it, within ErrorTailMax bytes and ErrorTailLines lines: the start
// goes first. Both are cleaned already.
func tailWith(tail, line string) string {
	if strings.Contains(tail, line) {
		return tail
	}
	return errorTail([]byte(tail+"\n"+line), false)
}

// errorReason is why a child that exited with code failed, for its
// run.ended's error: the line of all of b, its stderr as kept, that
// says so (event.ErrorLine), cleaned as errorLines cleans it, else its exit
// code. Read from all that is kept, not from the tail: a harness can print
// its error and then a list longer than the tail (agy 1.5.9 prints
// "error: invalid model selection ..." and then 22 lines of its models).
// said is whether the agent wrote it.
func errorReason(b []byte, cut bool, code int, hide ...string) (why string, said bool) {
	if l := event.ErrorLine(strings.Join(errorLines(b, cut, hide...), "\n")); l != "" {
		return l, true
	}
	return event.ExitError(code), false
}

// resultReason is the error a harness wrote on its stdout's error end
// (harness.Info.ErrorEnd), for run.ended's error: cleaned as errorLines
// cleans a stderr line, and cut to one line of at most event.ErrorLineMax
// bytes, as event.ErrorLine picks it. whole is all of it, cleaned the same,
// for the turn's error_tail: no stderr holds it. Both "" when it wrote none.
func resultReason(text string, hide ...string) (line, whole string) {
	if text == "" {
		return "", ""
	}
	whole = strings.Join(errorLines([]byte(text), false, hide...), "\n")
	return event.ErrorLine(whole), whole
}

// controlCodes are the places in s of its terminal control sequences, whole,
// in order. A harness writes them to its stderr even when it is not a
// terminal: Claude Code colours its "Error: ..." line, tput sgr0 writes
// "\x1b(B\x1b[m", a CLI sets its window title or wraps a link (OSC 8).
// Every kind ECMA-48 has is one, with ESC or with its 8-bit control:
//
//   - CSI (ESC [, U+009B): parameter and intermediate bytes, then a final
//     byte, as the colour code "\x1b[31m".
//   - OSC (ESC ], U+009D), to BEL or ST: a window title, a link.
//   - DCS, SOS, PM and APC (ESC P, X, ^, _, U+0090, 98, 9E, 9F), to ST.
//   - Any other ESC sequence: intermediate bytes, then a final byte, as
//     "\x1b(B" or a cursor save "\x1b7".
//
// ST is ESC \ or U+009C. A string not ended before its line is, or a CSI not
// finished, is only its introducer: one left open does not take the rest of
// the line with it.
func controlCodes(s string) [][2]int {
	var out [][2]int
	for i := 0; i < len(s); {
		if n := controlAt(s[i:]); n > 0 {
			out = append(out, [2]int{i, i + n})
			i += n
			continue
		}
		_, w := utf8.DecodeRuneInString(s[i:])
		i += w
	}
	return out
}

// controlAt is the length of the control sequence s starts with, 0 for none.
func controlAt(s string) int {
	c, n := utf8.DecodeRuneInString(s)
	if c == 0x1b {
		if len(s) < 2 {
			return 0
		}
		// An introducer written with ESC is the same as its 8-bit control.
		switch s[1] {
		case '[':
			c = 0x9b
		case ']':
			c = 0x9d
		case 'P', 'X', '^', '_':
			c = rune(s[1]) + 0x40
		default:
			k := 1 + inRange(s[1:], 0x20, 0x2f)
			if k < len(s) && s[k] >= 0x30 && s[k] <= 0x7e {
				return k + 1
			}
			return 0
		}
		n = 2
	}
	switch c {
	case 0x9b:
		k := n + inRange(s[n:], 0x30, 0x3f)
		k += inRange(s[k:], 0x20, 0x2f)
		if k < len(s) && s[k] >= 0x40 && s[k] <= 0x7e {
			return k + 1
		}
		return n
	case 0x9d, 0x90, 0x98, 0x9e, 0x9f:
		return n + stringEnd(s[n:], c == 0x9d)
	}
	return 0
}

// inRange is how many of s's first bytes are in [lo, hi].
func inRange(s string, lo, hi byte) int {
	k := 0
	for k < len(s) && s[k] >= lo && s[k] <= hi {
		k++
	}
	return k
}

// stringEnd is the length of a control string's body and its end (ST, or
// for an OSC BEL too), or 0 when a line break, another ESC or another 8-bit
// control comes first, or the text ends. ECMA-48 allows no C1 control in a
// string's body, and stopping at one keeps the scan linear: a text of
// unended 8-bit strings ("\u009da" again and again) was read to its line's
// end from each of them, quadratic work.
func stringEnd(s string, bel bool) int {
	for k := 0; k < len(s); k++ {
		switch {
		case bel && s[k] == 0x07:
			return k + 1
		case strings.HasPrefix(s[k:], "\x1b\\"), strings.HasPrefix(s[k:], "\u009c"):
			return k + 2
		case s[k] == '\n', s[k] == 0x1b:
			return 0
		case s[k] == 0xc2 && k+1 < len(s) && s[k+1] >= 0x80 && s[k+1] <= 0x9f: // U+0080 to U+009F
			return 0
		}
	}
	return 0
}

// cleanText is s with no terminal control sequence (controlCodes) and no
// control character but newlines and tabs, as a terminal shows it, with what
// redact finds hidden. Each place something was taken out is a seam
// (redact.ErrorTextAtSeams): a key a sequence split is whole in the text, and
// a key a sequence stood against, a word glued on its other side, still
// counts there. One reading of the text, and with no sequence in it, it is
// redact.ErrorText's.
func cleanText(s string, hide ...string) string {
	codes := controlCodes(s)
	var text strings.Builder
	text.Grow(len(s))
	var seams []int
	seam := func() {
		if n := len(seams); n == 0 || seams[n-1] != text.Len() {
			seams = append(seams, text.Len())
		}
	}
	for i := 0; i < len(s); {
		if len(codes) > 0 && codes[0][0] == i {
			seam()
			i = codes[0][1]
			codes = codes[1:]
			continue
		}
		r, w := utf8.DecodeRuneInString(s[i:])
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			seam()
		} else {
			text.WriteString(s[i : i+w])
		}
		i += w
	}
	return redact.ErrorTextAtSeams(text.String(), seams, hide...)
}

// errorLines are the non-empty lines of b, a child's stderr, as UTF-8 with
// no control characters but tabs, with each of hide and anything shaped
// like a secret replaced. cut says b lost its start (the buffer kept only
// its last bytes): then its first line is dropped, as it may start inside a
// secret that neither hide nor the shapes would know.
func errorLines(b []byte, cut bool, hide ...string) []string {
	if cut {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			return nil // one cut line: all of it may be part of a secret
		}
		b = b[i+1:]
	}
	// Before any cut, on the whole text, so a label and its value on the
	// next line are seen together: every credential this process handled,
	// then what looks like one. Hashes, ids, addresses and signatures stay
	// whole.
	s := cleanText(strings.ToValidUTF8(withC1(b), "�"), hide...)
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimRight(l, " \t"); l != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

// withC1 is b as a string, with each byte 0x80 to 0x9F that is not part of a
// UTF-8 character written as the C1 control it stands for (U+0080 to U+009F):
// a program that writes 8-bit controls writes them as single bytes, and
// strings.ToValidUTF8 would make each one U+FFFD before controlCodes saw it,
// so "token\x9b0m=" kept its "0m" between a name and its "=".
func withC1(b []byte) string {
	var out strings.Builder
	out.Grow(len(b))
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r == utf8.RuneError && n == 1 && b[0] >= 0x80 && b[0] <= 0x9f {
			out.WriteRune(rune(b[0]))
		} else {
			out.Write(b[:n])
		}
		b = b[n:]
	}
	return out.String()
}

// secretValues are the values of env's variables whose names say they hold
// a secret, such as an API key handed to the agent.
func secretValues(env []string) []string {
	var out []string
	for _, kv := range env {
		name, val, ok := strings.Cut(kv, "=")
		if ok && len(val) >= 6 && redact.SecretName(name) {
			out = append(out, val)
		}
	}
	return out
}
