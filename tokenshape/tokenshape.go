// Package tokenshape owns the shapes of the tokens AgentBus mints: their
// prefixes, and the one check that a value is one. The gateway's guard and
// the secret store's Sender both ask it, so a token AgentBus minted reaches
// no vendor on any path.
//
// It imports nothing of the module, so every package may use it.
package tokenshape

import (
	"encoding/base64"
	"strings"
)

// The prefixes of the tokens AgentBus mints, owned here: each place that
// mints one names its constant, so prefixes is every one. None is ever a
// vendor's credential, so none is ever sent to one (the gateway's
// vendorGuard, the secret store's Sender). A main
// token made before 0.6.15 has no prefix, so vendorGuard cannot tell it from
// a vendor's key; it is never handed to a turn (a limit, SECURITY.md).
const (
	// TokenPrefix: a turn's token for control (jobs/tokens.go) and a
	// runner's token (jobs/jobs.go).
	TokenPrefix = "abr_"
	// StandInPrefix: a turn's stand-in credential (jobs/tokens.go).
	StandInPrefix = "abs_"
	// TurnTokenPrefix: the engine's own turn token, retired in 0.6.15. Kept so
	// one an older build made is still never sent to a vendor.
	TurnTokenPrefix = "abt_"
	// TurnsTokenPrefix: the turns token, retired in 0.6.15. Kept as above.
	TurnsTokenPrefix = "abq_"
	// EnrollTokenPrefix: the enrollment token (cmd/agentbus).
	EnrollTokenPrefix = "abe_"
	// PersonTokenPrefix: the person's API keys since 0.6.15 (api/keys.go),
	// the first one a new install makes (cmd/agentbus) included.
	PersonTokenPrefix = "abp_"
	// OpenProofPrefix: agentbus open's proof for the socket in the data
	// folder (cmd/agentbus, opensock.go).
	OpenProofPrefix = "abo_"
)

var prefixes = []string{TokenPrefix, StandInPrefix, TurnTokenPrefix, TurnsTokenPrefix, EnrollTokenPrefix, PersonTokenPrefix, OpenProofPrefix}

// Is says v is a token AgentBus minted: it starts with one of prefixes.
func Is(v string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(v, p) {
			return true
		}
	}
	return false
}

// IsBytes is Is of b, read in place.
func IsBytes(b []byte) bool {
	for _, p := range prefixes {
		if len(b) >= len(p) && string(b[:len(p)]) == p {
			return true
		}
	}
	return false
}

// Prefixes is every prefix, for a test that checks each one.
func Prefixes() []string { return append([]string(nil), prefixes...) }

// Carries says v, a credential as it is sent (a header's value, a query
// parameter's value), carries a token AgentBus minted in any form AgentBus
// reads: whole or in a list, after a scheme, in base64 as Basic carries it,
// read as strict and lenient decoders read it, and under any number of
// %XX escapes (each layer Unescape gives). It is the one answer to that
// question: the gateway's guard asks it of each credential a call carries,
// and the secret store asks it of a value before it keeps or sends one. A
// value escaped deeper than MaxEscapeDepth is read as far as it goes.
func Carries(v string) bool {
	layers, _ := Unescape(v)
	for _, l := range layers {
		for _, f := range Forms(l) {
			if len(Tokens(f)) > 0 {
				return true
			}
		}
	}
	return false
}

// Forms is v as a credential is read wherever it is carried, header
// or query: v whole, and each token of AgentBus that a run of base64 in v
// carries as a whole field. So a token is found under any scheme that
// carries base64, alone or in a list or after a name and '=' (Basic
// carries base64 of "user:password", RFC 7617), with no scheme parsed
// (review r6 to r10: each parse of Basic missed a form).
//
// A run is split at '=' as at any other character base64 does not write,
// and decoded without padding (review r11: "session=<base64>" was one run).
// It is decoded from each of its first four places, since base64 is read in
// groups of four: so the work is linear in v. In what a run decodes to, a
// token counts only as a whole field, split at ':': Basic's user or
// password. A token's prefix inside other decoded text (a JWT's email
// that starts with StandInPrefix, then docs@example.com) is not
// one (review r11).
//
// A run is also read as lenient decoders read it (lenientTokens): Python's
// base64.b64decode skips every byte outside the alphabet, '=' too where it
// is no padding; Node's Buffer.from(s, "base64") skips every other byte,
// takes '-' and '_' as base64url's, and stops at the first '='. Checked
// 2026-12-21 on Python 3.9.6 and Node 22.23.5. Reported privately the same
// day: "Basic dXNl cjph..." was decoded only in fragments, and its key went
// to the vendor. So each value is read four more ways: with Python's
// alphabet or Node's, and either to its end (Node's to its first '=') or
// cut at each '=', ',' and ';', where a server splits a list or a cookie
// before it decodes.
//
// A value costs at most 20 decodes, none longer than the value: 4 of its
// runs, and 4 for each lenient reading.
func Forms(v string) []string {
	v = strings.TrimSpace(v)
	out := []string{v}
	seen := map[string]bool{}
	add := func(toks []string) {
		for _, t := range toks {
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	for _, run := range strings.FieldsFunc(v, notBase64Rune) {
		add(runTokens(run))
	}
	for _, url := range []bool{false, true} {
		whole := func(b byte) bool { return url && b == '=' }
		items := func(b byte) bool { return b == '=' || b == ',' || b == ';' }
		add(lenientTokens(v, url, whole))
		add(lenientTokens(v, url, items))
	}
	return out
}

// runTokens is each token of AgentBus that run, a run of base64, carries as
// a whole field once decoded from one of its first four places
// (Forms).
func runTokens(run string) []string {
	var out []string
	for d := 0; d < 4 && d < len(run); d++ {
		b, err := base64.RawStdEncoding.DecodeString(run[d:])
		if err != nil {
			continue
		}
		for _, f := range strings.Split(string(b), ":") {
			f = strings.TrimRight(f, "._-")
			if Is(f) && strings.IndexFunc(f, notTokenRune) < 0 {
				out = append(out, f)
			}
		}
	}
	return out
}

// lenientTokens is each token of AgentBus that v carries as a whole field,
// read as a lenient decoder reads base64: v is cut at each byte cut says,
// and in each piece every byte outside the alphabet is skipped (url: '-'
// and '_' are base64url's 62 and 63, as Node reads them). A decoder starts
// where the data starts, so each piece is decoded from these places, and
// from the three after each, as runTokens does:
//
//   - the piece's start, and after each byte it skips (a space, a ',');
//   - after a scheme: a word of letters at one of those places, then a run
//     of '+', as a query writes a space ("basic+dXNl...").
//
// Decoding from p gives the bytes decoding from p%4 gives, from byte
// 3*(p/4) on, so each piece is decoded 4 times, whatever the places, and
// each place costs its token check only: linear in v.
func lenientTokens(v string, url bool, cut func(byte) bool) []string {
	var out []string
	for len(v) > 0 {
		i := 0
		for i < len(v) && !cut(v[i]) {
			i++
		}
		out = append(out, pieceTokens(v[:i], url)...)
		if i == len(v) {
			break
		}
		v = v[i+1:]
	}
	return out
}

// pieceTokens is lenientTokens for one piece.
func pieceTokens(piece string, url bool) []string {
	clean := make([]byte, 0, len(piece))
	var starts []int           // in clean
	atStart, scheme := true, 0 // scheme: 1 in a word of letters, 2 in its '+'
	for i := 0; i < len(piece); i++ {
		c, ok := base64Byte(piece[i], url)
		if !ok {
			atStart, scheme = true, 0
			continue
		}
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		switch {
		case atStart:
			starts = append(starts, len(clean))
			atStart, scheme = false, 0
			if letter {
				scheme = 1
			}
		case scheme == 1 && piece[i] == '+':
			scheme = 2
		case scheme == 1 && !letter:
			scheme = 0
		case scheme == 2 && piece[i] != '+':
			starts = append(starts, len(clean))
			scheme = 0
		}
		clean = append(clean, c)
	}
	var out []string
	for r := 0; r < 4 && r < len(clean); r++ {
		out = append(out, decodedTokens(clean[r:], starts, r)...)
	}
	return out
}

// decodedTokens is each token of AgentBus in what c, base64 from place r of
// a piece, decodes to, as a whole field: one that begins where a decode
// from one of starts (or the three places after each) begins, or after a
// ':' past the first such place. At most one token ends at each ':', the
// longest, so what is returned is no longer than the decoded bytes.
func decodedTokens(c []byte, starts []int, r int) []string {
	n := len(c)
	if n%4 == 1 {
		n-- // Node drops a lone last character; Python refuses it
	}
	d, err := base64.RawStdEncoding.DecodeString(string(c[:n]))
	if err != nil {
		return nil // c holds the alphabet only, and n%4 != 1
	}
	begins := make([]bool, len(d)+1)
	first := len(d) + 1
	for _, s := range starts {
		for p := s; p < s+4; p++ {
			if p >= r && (p-r)%4 == 0 {
				a := 3 * (p - r) / 4
				if a < len(d) {
					begins[a] = true
					first = min(first, a)
				}
			}
		}
	}
	for i := first; i < len(d); i++ {
		if d[i] == ':' {
			begins[i+1] = true
		}
	}
	// nextColon[i] is where the field holding i ends; runEnd[i] is where
	// the run of token characters from i ends.
	nextColon := make([]int, len(d)+1)
	runEnd := make([]int, len(d)+1)
	nextColon[len(d)], runEnd[len(d)] = len(d), len(d)
	for i := len(d) - 1; i >= 0; i-- {
		nextColon[i], runEnd[i] = nextColon[i+1], runEnd[i+1]
		if d[i] == ':' {
			nextColon[i] = i
		}
		if notTokenRune(rune(d[i])) {
			runEnd[i] = i
		}
	}
	// Each place is checked in the decoded bytes, and only a token is
	// copied: a field may hold a place at nearly every byte, and a copy of
	// the field's rest at each was quadratic (review, 2026-12-21).
	var out []string
	done := -1              // the end of the last field a token was found in
	field, trimmed := -1, 0 // a field's end, and that end without its "._-"
	for a := first; a < len(d); a++ {
		end := nextColon[a]
		if !begins[a] || end == done {
			continue
		}
		if end != field {
			field, trimmed = end, end
			for trimmed > 0 && strings.IndexByte("._-", d[trimmed-1]) >= 0 {
				trimmed--
			}
		}
		if te := max(trimmed, a); IsBytes(d[a:te]) && runEnd[a] >= te {
			out = append(out, string(d[a:te]))
			done = end
		}
	}
	return out
}

// base64Byte is b as standard base64 writes it, if a lenient decoder reads
// it as base64: the alphabet, and '-' and '_' for url.
func base64Byte(b byte, url bool) (byte, bool) {
	switch {
	case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9', b == '+', b == '/':
		return b, true
	case url && b == '-':
		return '+', true
	case url && b == '_':
		return '/', true
	}
	return 0, false
}

// notBase64Rune is a character standard base64 does not write but as
// padding: '=' too.
func notBase64Rune(r rune) bool {
	return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '+' || r == '/')
}

// MaxEscapeDepth is how many times Unescape decodes. A real key is
// escaped once at most; a deeper one is refused, never sent unread, and the
// limit keeps the work linear in the value (review r6: one pass per layer
// was quadratic).
const MaxEscapeDepth = 8

// Unescape is s and each form of it one more pass of %XX decoding
// gives, until a pass changes nothing; a bad escape is kept as it is
// (url.PathUnescape gives up on the whole of s at one, and url.Query drops
// the part that holds it, yet both leave as sent: review r2). Every layer is
// read, since a vendor may decode any number of times: once, most often.
// '+' is left as it is: as a space it would break base64 one layer down
// (review r8). ok is false when the last layer still holds an escape after
// MaxEscapeDepth passes: s cannot be read whole.
func Unescape(s string) (layers []string, ok bool) {
	layers = []string{s}
	for range MaxEscapeDepth {
		var b strings.Builder
		changed := false
		for i := 0; i < len(s); i++ {
			if s[i] == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
				b.WriteByte(unhex(s[i+1])<<4 | unhex(s[i+2]))
				i += 2
				changed = true
				continue
			}
			b.WriteByte(s[i])
		}
		if !changed {
			return layers, true
		}
		s = b.String()
		layers = append(layers, s)
	}
	// The last pass may have removed the last escape (review r6).
	return layers, !hasEscape(s)
}

func hasEscape(s string) bool {
	for i := 0; i+2 < len(s); i++ {
		if s[i] == '%' && isHex(s[i+1]) && isHex(s[i+2]) {
			return true
		}
	}
	return false
}

func isHex(c byte) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }

func unhex(c byte) byte {
	switch {
	case c >= 'a':
		return c - 'a' + 10
	case c >= 'A':
		return c - 'A' + 10
	}
	return c - '0'
}

// Tokens is each token AgentBus minted in s: s is read in pieces
// split at every character no such token holds, and a piece is one when it
// starts with one of prefixes. So no scheme or list hides one, and a
// vendor's own token with a prefix inside it is not one. A piece that ends
// in '.', '_' or '-' is given without them too: they are also punctuation,
// and the token itself may stop before them (review r4: "T." in a header,
// "T" in the body).
func Tokens(s string) []string {
	var out []string
	for _, piece := range strings.FieldsFunc(s, notTokenRune) {
		if Is(piece) {
			out = append(out, piece)
			if t := strings.TrimRight(piece, "._-"); t != piece {
				out = append(out, t)
			}
		}
	}
	return out
}

// notTokenRune is a character no token of AgentBus holds: they are letters,
// digits, '_', '.' and '-'.
func notTokenRune(r rune) bool {
	return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == '-')
}
