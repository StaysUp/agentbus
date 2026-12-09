package run

// An agent's last error lines, for its turn's run.ended when it exits
// with an error: what it wrote to stderr, bounded, with anything shaped
// like a secret hidden by package redact. Without it the record says only
// "failed", and the reason sits in the runner's own log
// (logs/runs/<session>.log).

import (
	"bytes"
	"regexp"
	"sort"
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

// colourCode is a terminal control sequence (ECMA-48 CSI), such as the
// "\x1b[31m" a coloured line starts with. A harness writes them to its
// stderr even when it is not a terminal, as Claude Code colours its
// "Error: ..." line.
var colourCode = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]")

// cleanText is s with no terminal control sequence and no control character
// but newlines and tabs, and with what redact finds hidden. It is looked for
// in two readings of s: with each sequence removed whole, and with only its
// ESC dropped, as the "[0m" left behind was read before. Each finds what the
// other misses: removed, a code no longer sits against a key's start or
// between a name and its "="; left, its "[" and "~" still end the word before
// it. A part hidden in either is hidden in the text, which is the first.
func cleanText(s string, hide ...string) string {
	// A reading: its bytes, and where each one is in s.
	type reading struct {
		text []byte
		at   []int
	}
	var whole, kept reading
	codes := colourCode.FindAllStringIndex(s, -1)
	for i, r := range s {
		for len(codes) > 0 && codes[0][1] <= i {
			codes = codes[1:]
		}
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			continue
		}
		inCode := len(codes) > 0 && codes[0][0] <= i
		for k := i; k < i+utf8.RuneLen(r); k++ {
			kept.text, kept.at = append(kept.text, s[k]), append(kept.at, k)
			if !inCode {
				whole.text, whole.at = append(whole.text, s[k]), append(whole.at, k)
			}
		}
	}
	hidden := make([]bool, len(s))
	for _, rd := range []reading{whole, kept} {
		// In order, each byte marked once: a name's part runs to the end of
		// the text, so many names overlap on most of it.
		found := redact.Find(string(rd.text), hide...)
		sort.Slice(found, func(a, b int) bool { return found[a][0] < found[b][0] })
		done := 0
		for _, p := range found {
			for k := max(p[0], done); k < p[1]; k++ {
				hidden[rd.at[k]] = true
			}
			done = max(done, p[1])
		}
	}
	// One Marker for each run of hidden bytes, a removed code inside it too.
	var out strings.Builder
	in := false
	for k, c := range whole.text {
		if hidden[whole.at[k]] {
			if !in {
				out.WriteString(redact.Marker)
			}
			in = true
			continue
		}
		in = false
		out.WriteByte(c)
	}
	return out.String()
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
	s := cleanText(strings.ToValidUTF8(string(b), "�"), hide...)
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimRight(l, " \t"); l != "" {
			lines = append(lines, l)
		}
	}
	return lines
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
