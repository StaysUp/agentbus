package run

// An agent's last error lines, for its turn's run.ended when it exits
// with an error: what it wrote to stderr, bounded, with anything shaped
// like a secret hidden. Without it the record says only "failed", and the
// reason sits in the runner's own log (logs/runs/<session>.log).

import (
	"bytes"
	"regexp"
	"strings"
	"unicode"

	"github.com/staysup/agentbus/event"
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

// hidden replaces what looks like a secret.
const hidden = "[hidden]"

var (
	// A value after a name that says it is a secret: key=..., "token": "...".
	// A value in quotes is the whole quoted run, spaces and all.
	secretNamed = regexp.MustCompile(`(?i)((?:api[_-]?key|access[_-]?key|secret(?:[_-]?key)?|private[_-]?key|token|password|passwd|authorization|cookie|credential)s?["']?\s*[:=]\s*)(?:"[^"]+"|'[^']+'|["']?[^\s"',;&]{4,})`)
	// The value after a flag that names a secret: --password x, -token "x y".
	secretFlag = regexp.MustCompile(`(?i)(--?(?:api[_-]?key|access[_-]?key|secret(?:[_-]?key)?|private[_-]?key|token|password|passwd)\s+)(?:"[^"]+"|'[^']+'|["']?[^\s"',;&]{4,})`)
	// The password in a URL: scheme://user:password@host, the user name
	// possibly empty (redis://:password@host). A ? or # ends the part before
	// the host, so an @ in a query or fragment is not taken for it.
	secretURL = regexp.MustCompile(`(://[^\s/:@?#]*:)[^\s/@?#]+@`)
	// The word after Bearer or Basic.
	secretScheme = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`)
	// A long run of key-shaped characters: API keys, tokens, JWT parts.
	secretShaped = regexp.MustCompile(`[A-Za-z0-9_+=-]{32,}`)
	// The name of an environment variable that holds a secret.
	secretEnv = regexp.MustCompile(`(?i)(key|token|secret|password|passwd|auth|credential|cookie)`)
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

// errorReason is why a child that exited with code failed, for its
// run.ended's error: the line of all of b, its stderr as kept, that
// says so (event.ErrorLine), cleaned as errorLines cleans it, else its exit
// code. Read from all that is kept, not from the tail: a harness can print
// its error and then a list longer than the tail (agy 1.5.9 prints
// "error: invalid model selection ..." and then 22 lines of its models).
func errorReason(b []byte, cut bool, code int, hide ...string) string {
	if l := event.ErrorLine(strings.Join(errorLines(b, cut, hide...), "\n")); l != "" {
		return l
	}
	return event.ExitError(code)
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
	s := strings.ToValidUTF8(string(b), "�")
	for _, h := range hide {
		if len(h) >= 6 {
			s = strings.ReplaceAll(s, h, hidden)
		}
	}
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimRight(l, " \t"); l != "" {
			lines = append(lines, l)
		}
	}
	for i, l := range lines {
		l = secretScheme.ReplaceAllString(l, "$1 "+hidden)
		l = secretURL.ReplaceAllString(l, "${1}"+hidden+"@")
		l = hideValue(secretNamed, l)
		l = hideValue(secretFlag, l)
		lines[i] = secretShaped.ReplaceAllStringFunc(l, func(m string) string {
			if m == hidden || !strings.ContainsAny(m, "0123456789") {
				return m // a long word, not a key
			}
			return hidden
		})
	}
	return lines
}

// hideValue hides the value each match of re holds, keeping group 1 (the name
// and its separator, or the flag and its space). A quoted value is hidden
// whole with its quotes kept; a value whose closing quote is missing keeps its
// opening one.
func hideValue(re *regexp.Regexp, s string) string {
	return re.ReplaceAllStringFunc(s, func(m string) string {
		g := re.FindStringSubmatch(m)
		rest := m[len(g[1]):]
		q := ""
		if rest[0] == '"' || rest[0] == '\'' {
			q = rest[:1]
		}
		if q != "" && len(rest) >= 2 && rest[len(rest)-1] == rest[0] {
			return g[1] + q + hidden + q
		}
		return g[1] + q + hidden
	})
}

// secretValues are the values of env's variables whose names say they hold
// a secret, such as an API key handed to the agent.
func secretValues(env []string) []string {
	var out []string
	for _, kv := range env {
		name, val, ok := strings.Cut(kv, "=")
		if ok && len(val) >= 6 && secretEnv.MatchString(name) {
			out = append(out, val)
		}
	}
	return out
}
