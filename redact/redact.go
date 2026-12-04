// Package redact hides credentials in text. It is the one redactor of the
// module, and it imports nothing of the module, so every package may use it.
//
// It knows a credential in two ways.
//
// By its value (known.go): every credential this process handled -- a header a
// gateway sent or got, a token or key a turn was given -- is remembered, in
// memory only, and hidden in the vendor and tool text it records: events and
// kept request and reply bodies, and its run logs and what a runner sends
// control. A file a turn writes is the person's own and is not changed. JSON is matched on its decoded strings. An
// exact value never matches ordinary text, so this is safe in the
// conversation too. In String, exact values and the guesses by look are
// matched on the same text and replaced together.
//
// By its look (String): a table of the prefixes vendors and AgentBus give
// their keys and tokens (Shapes), and the places a secret sits -- after a name
// that says it is one (api_key: ..., X-Api-Key: ..., password=...), after a
// flag that does, after Bearer or Basic, in a URL's password, and between a
// PEM private key's BEGIN and END lines. A guess can
// change ordinary text, so the store runs it on the fields that say why
// something ended, never on the conversation. A run of letters and digits with
// neither a known prefix nor a place is left alone, so ids, hashes, commit
// ids, blockchain addresses and transaction signatures pass unchanged, in
// error text too.
package redact

import (
	"regexp"
	"strings"
	"unicode"
)

// Marker replaces a credential. Fixed wording: the rest of the text stays as
// it was.
const Marker = "[hidden]"

// A Shape is one kind of credential, known by how it looks.
type Shape struct {
	Name string // what it is, such as an Anthropic key
	re   *regexp.Regexp
}

// Shapes are the kinds of credential known by their look. Per-vendor facts
// live here as data, one row each; nothing else in the module branches on a
// vendor to hide a key. A row's minimum length is short enough to catch a key
// an error message cut, long enough to leave a word alone (and a cut keeps no
// part-word: Cut). A new row goes with a case in redact_test.go.
var Shapes = []Shape{
	{"an Anthropic key", regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{8,}`)},
	{"an OpenRouter key", regexp.MustCompile(`\bsk-or-[A-Za-z0-9_-]{8,}`)},
	// sk-proj-, sk-svcacct-, sk-admin- and the older sk- with no kind.
	{"an OpenAI key", regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`)},
	{"a Google API key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}`)},
	{"an xAI key", regexp.MustCompile(`\bxai-[A-Za-z0-9_-]{20,}`)},
	// Personal (ghp_), OAuth (gho_), app (ghs_, ghu_) and refresh (ghr_)
	// tokens, and fine-grained personal tokens.
	{"a GitHub token", regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`)},
	// A long-term (AKIA) or temporary (ASIA) access key id.
	{"an AWS access key id", regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	// Header and claims are base64url JSON objects. "{" then a quote or a
	// space encodes as ey, "{" then a line break or a tab as ew (RFC 7519
	// allows the white space). The signature may be empty (alg none).
	{"a JWT", regexp.MustCompile(`\be[wy][A-Za-z0-9_-]{8,}\.e[wy][A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*`)},
	// AgentBus's own: turns (abq_), enrollment (abe_), a runner's turn
	// (abr_), a turn's own (abt_), a turn's stand-in credential (abs_) and a
	// listing of models (abm_). The main token has no prefix: 64 hex digits
	// look like a SHA-256, so only its value finds it (known.go).
	{"an AgentBus token", regexp.MustCompile(`\bab[eqrstm]_[A-Za-z0-9._-]{16,}`)},
}

// The rules that know a secret by its place.
var (
	// A value after a name that says it is a secret: key=..., "token": "...",
	// X-Api-Key: ..., api_key:... The value may start on the next line, as
	// in formatted JSON. A value in quotes is the whole quoted run, spaces
	// and escaped quotes and all, its quotes escaped or not (a raw JSON body);
	// one not in quotes runs to white space, a quote, a comma or a bracket.
	// After Authorization, a Bearer or Basic is part of the name, so the
	// token after it is hidden whatever its letters. "token" takes no plural:
	// max_tokens=4096 is a count.
	named = regexp.MustCompile(`(?i)((?:api[_-]?keys?|access[_-]?keys?|secret(?:[_-]?key)?s?|private[_-]?keys?|token|passwords?|passwd|authorization|cookies?|credentials?)\\?["']?[ \t]*[:=]\s*(?:(?:bearer|basic)[ \t]+)?)` + value)
	// The value after a flag that names a secret: --password x, -token "x y".
	// A flag starts a word: the -api-key of x-api-key is no flag.
	flag = regexp.MustCompile(`(?i)(?:^|\s)(--?(?:api[_-]?key|access[_-]?key|secret(?:[_-]?key)?|private[_-]?key|token|password|passwd)[ \t]+)` + value)
	// The password in a URL: scheme://user:password@host, the user name
	// possibly empty (redis://:password@host), up to the last @ before the
	// host, as Go's url.Parse splits it. A / ? or # ends the part before the
	// host, so an @ in a path, query or fragment is not taken for it.
	inURL = regexp.MustCompile(`(://[^\s/:@?#]*:)[^\s/?#]+@`)
	// The word after Bearer or Basic: hidden unless it is an ordinary word
	// (isWord) shorter than 16 letters, as in "Basic authentication".
	scheme = regexp.MustCompile(`(?i)\b(bearer|basic)[ \t]+([A-Za-z0-9._~+/=-]{8,})`)
	// A PEM block's BEGIN or END line (RFC 7468): five dashes, the word, a
	// label of capitals and digits split by single spaces or hyphens, five
	// dashes. pemSpans reads only these lines, never what is between them.
	pemLine = regexp.MustCompile(`-----(BEGIN|END) ([A-Z0-9]+(?:[ -][A-Z0-9]+)*)-----`)
)

// pemHas is in the label of every PEM private key (PKCS #1 and #8, EC, DSA,
// OpenSSH, encrypted, PGP's PRIVATE KEY BLOCK): a text without it holds none,
// and pemSpans is not run on it.
const pemHas = "PRIVATE KEY"

// pemSpans calls add with the place of each PEM private key in s: from its
// BEGIN line through its END line, whatever is between. Only the BEGIN and
// END lines are read. A key's armor headers, body, escapes and white space
// are never matched on their look, so none of them can end a key early: a
// pattern of the body leaked five ways in two rounds of review of #229
// before this rule replaced it.
//
// Where a key's BEGIN or END line is missing, as when a bound cut the text
// inside the key, the nearest other PEM line takes its place, else the edge
// of the text: a key cut before its END is hidden to the next BEGIN line or
// the end of the text, one whose BEGIN was cut (a tail of stderr) from the
// start of the text or the last PEM line. Text between a cut key and that
// edge, such as an error line after it, is hidden with the key: hiding too
// much is the safe way. A certificate or a public key is no secret; its own
// lines and body are left alone.
func pemSpans(s string, add func(i, j int)) {
	open := -1 // where the key being read began, -1 when none is
	from := 0  // where a key whose BEGIN is missing begins
	for _, m := range pemLine.FindAllStringSubmatchIndex(s, -1) {
		begin, private := s[m[2]:m[3]] == "BEGIN", privateLabel(s[m[4]:m[5]])
		switch {
		case open >= 0 && private && !begin:
			add(open, m[1]) // through its END line
			open = -1
		case open >= 0:
			add(open, m[0]) // cut before its END: to this line
			open = -1
		case private && !begin:
			add(from, m[1]) // its BEGIN is missing
		}
		if begin && private {
			open = m[0]
		}
		from = m[1]
	}
	if open >= 0 {
		add(open, len(s))
	}
}

// privateLabel says a PEM label names a private key: PRIVATE KEY, maybe
// after the words of its kind (RSA, OPENSSH, ENCRYPTED), maybe with PGP's
// BLOCK after it.
func privateLabel(l string) bool {
	l = strings.TrimSuffix(l, " BLOCK")
	return l == pemHas || strings.HasSuffix(l, " "+pemHas)
}

// value is a secret's value after its name or flag: in escaped quotes, in
// quotes, or bare.
const value = `(?:\\"(?:[^\\\n]|\\[^"\n])+\\"|"(?:[^"\\\n]|\\.)+"|'(?:[^'\\\n]|\\.)+'|["']?[^\s"'\\,)\]}]{4,})`

// String is s with every credential this process handled (Known), each of
// known, and anything that looks like a secret replaced by Marker. Every rule
// is matched on s as it is and the parts are replaced in one pass, so no rule
// hides less because another went first. known are values the caller knows
// are secret; one shorter than 6 bytes is not looked for, as it would hide
// ordinary words. String of its own result is that result.
func String(s string, known ...string) string {
	if s == "" {
		return s
	}
	var sp spans
	Known.find(s, sp.add)
	for _, k := range known {
		if len(k) < 6 {
			continue
		}
		for off := 0; ; {
			i := strings.Index(s[off:], k)
			if i < 0 {
				break
			}
			sp.add(off+i, off+i+len(k))
			off += i + len(k)
		}
	}
	for _, m := range scheme.FindAllStringSubmatchIndex(s, -1) {
		if w := s[m[4]:m[5]]; isWord(w) && len(w) < 16 {
			continue // "Basic authentication", "Bearer tokens"
		}
		sp.add(m[4], m[5])
	}
	for _, m := range inURL.FindAllStringSubmatchIndex(s, -1) {
		sp.add(m[3], m[1]-1) // after "://user:", before the "@"
	}
	if strings.Contains(s, pemHas) {
		pemSpans(s, sp.add)
	}
	valueSpans(named, s, sp.add)
	valueSpans(flag, s, sp.add)
	for _, sh := range Shapes {
		for _, m := range sh.re.FindAllStringIndex(s, -1) {
			sp.add(m[0], m[1])
		}
	}
	return sp.apply(s)
}

// isWord says w is an ordinary word: letters only, the first maybe a capital
// and the rest small. A credential mixes cases, or holds a digit or a symbol.
func isWord(w string) bool {
	for i, r := range w {
		if !unicode.IsLetter(r) || (i > 0 && unicode.IsUpper(r)) {
			return false
		}
	}
	return true
}

// valueSpans calls add with the place of the value each match of re holds,
// after what comes before it (the name and its separator, or the flag and its
// space). A quoted value is hidden inside its quotes; one whose closing quote
// is missing, after its opening one. A value that is exactly Marker was
// hidden already.
func valueSpans(re *regexp.Regexp, s string, add func(i, j int)) {
	for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
		i, j := m[3], m[1] // the value: from the end of group 1 to the match's end
		rest := s[i:j]
		q := ""
		switch {
		case strings.HasPrefix(rest, `\"`):
			q = `\"`
		case rest[0] == '"' || rest[0] == '\'':
			q = rest[:1]
		}
		in, out := i+len(q), j
		if q != "" && len(rest) >= 2*len(q) && strings.HasSuffix(rest, q) {
			out = j - len(q)
		}
		if strings.HasPrefix(s[in:], Marker) && in+len(Marker) >= out {
			continue // hidden already: a bare value stops before its ]
		}
		add(in, out)
	}
}

// Cut is s cut to at most n bytes, then " (cut)", when it is longer; else s.
// The cut ends at white space, never inside a word, so no part of a key is
// kept: a part would be too short for its shape and would not equal its known
// value.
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
