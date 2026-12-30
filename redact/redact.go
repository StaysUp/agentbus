// Package redact hides credentials in text. It is the one redactor of the
// module, and it imports nothing of the module, so every package may use it.
//
// It knows a credential in two ways.
//
// By its value (known.go): every credential this process handled -- a header a
// gateway sent or got, a token or key a turn was given -- is remembered, in
// memory only, and hidden in the vendor and tool text it records: events and
// kept request and reply bodies, and its run logs and what a runner sends
// control. A file a turn writes is the person's own and is not changed. JSON is
// matched on its decoded strings, and any text also with its JSON escapes
// decoded (escapes.go), as it may be JSON or hold some. An exact value never
// matches ordinary text, so this is safe in the conversation too. In String,
// exact values and the guesses by look are matched on the same text and
// replaced together.
//
// By its look (String): a table of the prefixes vendors and AgentBus give
// their keys and tokens (Shapes), and the places a secret sits -- after a name
// that says it is one (api_key: ..., X-Api-Key: ..., password=...), after a
// flag that does, after Bearer or Basic, in a URL's password. After a name or
// a flag, the rest of the text is hidden, whatever its shape. A guess can
// change ordinary text, so the store runs it on the fields that say why
// something ended, never on the conversation. A run of letters and digits with
// neither a known prefix nor a place is left alone, so ids, hashes, commit
// ids, blockchain addresses and transaction signatures pass unchanged, in
// error text too.
package redact

import (
	"regexp"
	"sort"
	"strconv"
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
	// glued is set on a shape whose own match can glue onto another of
	// its own kind with no separator: FindAllStringIndex only starts
	// looking for its next match after the last one it kept, so a real
	// credential right after a lookalike can have its own prefix eaten by
	// the lookalike's match and never be found at all. Set true only on a
	// shape with no \b at either end (see the comment on those rows
	// below); it costs the shape's matching one scan per start position
	// instead of one scan total, so it stays off the common case.
	glued bool
	// hints are literals of which every match holds one: a text that holds
	// none is not looked through. A row that starts with (?:\b|_) has no
	// literal prefix for the expression to skip to, so it reads every byte
	// of every text, and fourteen such rows doubled the time an error text
	// took (#570's rule); a look for its literals costs a fraction of that.
	// nil looks through every text.
	hints []string
}

// mayMatch says sh may match in s: it has no hints, or s holds one of them.
func (sh Shape) mayMatch(s string) bool {
	if sh.hints == nil {
		return true
	}
	for _, h := range sh.hints {
		if strings.Contains(s, h) {
			return true
		}
	}
	return false
}

// ownShape is AgentBus's own credentials by their prefix (the Shapes row
// below). Known hides it too (match.go), so every process hides every
// AgentBus credential in everything it records, one it never handled
// included: an API key a Direct agent made reaches a runner's record inside
// the agent's tool output, and only control knew its value (found in
// review, 2026-12-09).
//
// Right after an underscore a snake_case name such as mean_abs_error_v2 has
// the same look, so there the prefix counts only with the hex every AgentBus
// credential starts with: 64 digits or more, or the 16 of a runner's id in a
// turn's token (abr_run_<id>.<attempt>.<number>.<sum>, jobs/tokens.go).
var ownShape = regexp.MustCompile(`\bab[eoqrstmp]_[A-Za-z0-9._-]{16,}|_ab[eoqrstmp]_(?:run_)?[0-9a-f]{16,}[A-Za-z0-9._-]*`)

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

// awsKeyID is the AWS row's shape: wordEnd reads the end of its matches.
var awsKeyID = regexp.MustCompile(`(?:\b|_)(?:AKIA|ASIA)[0-9A-Z]{16}`)

// wordEnd says the match of sh that ends at j in s is not the start of a
// longer word: a row of a fixed length, the AWS row, is no key when a letter
// or a digit comes right after it. Every other row's match runs on to the
// end of its word already. A seam (mark) right after the match, which it
// may have taken in, is a border, as a space is.
func (sh Shape) wordEnd(s string, j int) bool {
	return sh.re != awsKeyID || j == len(s) || !wordByte(s[j]) || s[j-1] == mark
}

// Shapes are the kinds of credential known by their look. Per-vendor facts
// live here as data, one row each; nothing else in the module branches on a
// vendor to hide a key. A row's minimum length is short enough to catch a key
// an error message cut, long enough to leave a word alone (and a cut keeps no
// part-word: Cut). A new row goes with a case in redact_test.go.
//
// A row that anchors its prefix starts with (?:\b|_), not \b alone: _ is a
// word character, so \b missed a key an error glued to a word with an
// underscore (invalid_auth_xoxb-...), while dropping \b would match inside a
// longer word (myxoxb-...). The _ is kept out of the hidden part (keyStart)
// (#570).
var Shapes = []Shape{
	{Name: "an Anthropic key", re: regexp.MustCompile(`(?:\b|_)sk-ant-[A-Za-z0-9_-]{8,}`), hints: []string{"sk-ant-"}},
	{Name: "an OpenRouter key", re: regexp.MustCompile(`(?:\b|_)sk-or-[A-Za-z0-9_-]{8,}`), hints: []string{"sk-or-"}},
	// sk-proj-, sk-svcacct-, sk-admin- and the older sk- with no kind.
	{Name: "an OpenAI key", re: regexp.MustCompile(`(?:\b|_)sk-[A-Za-z0-9_-]{16,}`), hints: []string{"sk-"}},
	{Name: "a Google API key", re: regexp.MustCompile(`(?:\b|_)AIza[0-9A-Za-z_-]{20,}`), hints: []string{"AIza"}},
	{Name: "an xAI key", re: regexp.MustCompile(`(?:\b|_)xai-[A-Za-z0-9_-]{20,}`), hints: []string{"xai-"}},
	// Personal (ghp_), OAuth (gho_), app (ghs_, ghu_) and refresh (ghr_)
	// tokens, and fine-grained personal tokens.
	{Name: "a GitHub token", re: regexp.MustCompile(`(?:\b|_)(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`), hints: []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_"}},
	// A long-term (AKIA) or temporary (ASIA) access key id: exactly 20
	// characters, which no letter or digit touches at either end, though an
	// underscore may (#644, denied_AKIA..._rejected). Its start is the
	// (?:\b|_) of the rows above; its end is checked after the match
	// (wordEnd), as RE2 has no look-ahead, so a longer run of capitals
	// (ASIAPACIFICREGIONSERVERS) stays.
	{Name: "an AWS access key id", re: awsKeyID, hints: []string{"AKIA", "ASIA"}},
	// Header and claims are base64url JSON objects. "{" then a quote or a
	// space encodes as ey, "{" then a line break or a tab as ew (RFC 7519
	// allows the white space). The signature may be empty (alg none).
	{Name: "a JWT", re: jwt, hints: []string{".ey", ".ew"}},
	// AgentBus's own: turns (abq_), enrollment (abe_), a runner's turn
	// (abr_), a turn's own (abt_), a turn's stand-in credential (abs_), a
	// listing of models (abm_), and the person's API keys (abp_, every key
	// made since 0.6.15). A key that was an older install's main token has
	// no prefix: 64 hex digits look like a SHA-256, so only its value finds
	// it (known.go), on a start that reads it from the token file.
	{Name: "an AgentBus token", re: ownShape, hints: []string{"abe_", "abo_", "abq_", "abr_", "abs_", "abt_", "abm_", "abp_"}},
	// Personal (glpat-), deploy (gldt-), runner (glrt-) and pipeline
	// trigger (glptt-) tokens.
	{Name: "a GitLab token", re: regexp.MustCompile(`(?:\b|_)gl(?:pat|dt|rt|ptt)-[A-Za-z0-9_-]{20,}`), hints: []string{"glpat-", "gldt-", "glrt-", "glptt-"}},
	// hf_hub_download and npm_config_cache have an _ inside the run.
	{Name: "a Hugging Face token", re: regexp.MustCompile(`(?:\b|_)hf_[A-Za-z0-9]{30,}`), hints: []string{"hf_"}},
	{Name: "an npm token", re: regexp.MustCompile(`(?:\b|_)npm_[A-Za-z0-9]{30,}`), hints: []string{"npm_"}},
	// Bot, user and other xox?- tokens, and app-level tokens in the form
	// Slack issues them, with a version digit (xapp-1-...): xapp- alone is
	// also Linux Mint's XApp (xapp-sn-watcher, xapp-gtk3-module).
	{Name: "a Slack token", re: regexp.MustCompile(`(?:\b|_)(?:xox[abeoprs]-|xapp-[0-9]-)[A-Za-z0-9-]{10,}`), hints: []string{"xox", "xapp-"}},
	// Secret (sk_) and restricted (rk_) keys, live and test.
	{Name: "a Stripe key", re: regexp.MustCompile(`(?:\b|_)(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}`), hints: []string{"k_live_", "k_test_"}},
	// These four rows have no \b at either end (found in review, 2026-12-14):
	// each one's own literal prefix (pypi-, dckr_pat_, do[opr]_v1_, SG.) is
	// distinctive enough on its own, and \b failed between two word
	// characters, leaking the credential whole when an error glued a word
	// straight onto either end with no space (a prefix with no separator
	// before it, or a suffix such as ..._rejected after).
	//
	// From twine upload / uv publish stderr. Its macaroon body is base64,
	// which an ordinary hyphenated name such as pypi-release-candidate is
	// not: a required upper-case run tells the two apart, without
	// narrowing the length a vendor's own cut leaves.
	// Not glued: its quantifier is open-ended, so one greedy match already
	// swallows a lookalike glued right before a real token into itself,
	// rather than stopping short of it; the overlap scan buys nothing
	// here and costs quadratic work on long input (found in review,
	// 2026-12-14, round 4).
	{Name: "a PyPI API token", re: regexp.MustCompile(`pypi-[A-Za-z0-9_-]*[A-Z][A-Za-z0-9_-]{19,}`)},
	// From docker login / docker push stderr. Not glued, same reasoning.
	{Name: "a Docker Hub personal access token", re: regexp.MustCompile(`dckr_pat_[A-Za-z0-9_-]{16,}`)},
	// A personal (dop_v1_), OAuth access (doo_v1_) or OAuth refresh
	// (dor_v1_) token, each a 64-digit hex value. The fixed count already
	// bounds the match at both ends, so dropping \b does not swallow more.
	{Name: "a DigitalOcean token", re: regexp.MustCompile(`do[opr]_v1_[0-9a-f]{64}`), glued: true},
	// SG.<22 chars>.<43 chars>, the same reasoning as DigitalOcean above.
	{Name: "a SendGrid API key", re: regexp.MustCompile(`SG\.[A-Za-z0-9_-]{22}\.[A-Za-z0-9_-]{43}`), glued: true},
	// A PEM private key, from its BEGIN line through its END line, whatever
	// lies between. One cut before its END is hidden to the end of the text;
	// one whose BEGIN was cut, by pemEnds. A CERTIFICATE or PUBLIC KEY block
	// is left whole.
	{Name: "a PEM private key", re: pemKey},
}

// secretFlag is a command-line flag whose name says its value is a secret,
// bare or prefixed: --password, -token, --github-token. flag and quotedFlag
// are the two ways a command is printed around it.
const secretFlag = `--?(?:[a-z0-9]+(?:[_-][a-z0-9]+)*[_-])?(?:api[_-]?key|access[_-]?key|account[_-]?key|secret(?:[_-]?key)?|private[_-]?key|token|password|passwd|passphrase|credential)`

// One argument of a command as printers quote it, which quotedFlag reads for
// the flag and its value alike:
//
//   - '...' or "..." in Python's and PHP's repr, Ruby's inspect, Rust's
//     Debug, Go's %q and %#v, JSON, PowerShell and a shell's quotes;
//   - `...` in Node's util.inspect, when the argument holds both quotes,
//     and in Go's %#q;
//   - b'...' and b"..." in Python's repr of bytes, u'...' in Python 2's of
//     text;
//   - $'...' in bash's set -x and printf %q, for an argument with a control
//     character in it.
//
// Each quote may be escaped any number of times, as in JSON inside a JSON
// string. An argument ends at the quote it opened with, escaped as many
// times: "it's" and "say \"x\"" are one argument each. RE2 has no back
// reference, so the expressions take any quote, and quotedSpan reads which
// (sameQuote). Java's Arrays.toString and List.toString quote nothing
// ([mysql, --password, x]), and are not read: with no quotes, such a list
// is also how prose lists flags.
const (
	quoteChar = "[\"'`]"
	argOpen   = `(?:[bBuU]|\$)?(\\*)(` + quoteChar + `)`
	argClose  = `(\\*)(` + quoteChar + `)`
	// argSep is what stands between two arguments: white space, or a comma
	// with white space around it, a line break or a tab escaped any number
	// of times too (Node and Rust print a long list one argument a line).
	argSep = `(?:(?:\s|\\+[nrt])*,(?:\s|\\+[nrt])*|(?:\s|\\+[nrt])+)`
)

// The rules that know a secret by its place.
var (
	// A name that says its value is a secret, and its separator: key=...,
	// "token": ..., X-Api-Key: ..., api_key:..., or a header's name of two
	// or more words joined by - whose last is a secret word
	// (Ocp-Apim-Subscription-Key:). Names joined by _ are not widened so:
	// they are code's, as foreign_key is. Each word of the list matches at
	// the end of a longer name too, so access_token: and GITHUB_TOKEN= are
	// hidden, and so is unexpected_token:, a cost taken knowingly. Azure's
	// AccountKey (a storage account's key, #233) is account_key here. The
	// separator, and the value, may start on the next line, as JSON allows. "token" takes no plural:
	// max_tokens=4096 is a count.
	named = regexp.MustCompile(`(?i)((?:api[_-]?keys?|access[_-]?keys?|account[_-]?keys?|secret(?:[_-]?key)?s?|private[_-]?keys?|token|passwords?|passwd|passphrases?|authorization|(?:set-)?cookies?|credentials?|\b[a-z0-9]+(?:-[a-z0-9]+)*-(?:key|apikey|token|secret|password|passwd|passphrase|authorization|credential|cookie|signature))\\?["']?\s*[:=]\s*)`)
	// A header line whose name says its value is a secret
	// (SecretName): the value is hidden to the end of the line.
	headerLine = regexp.MustCompile(`(?m)^[ \t]*([A-Za-z0-9][A-Za-z0-9_-]*)[ \t]*:[ \t]*([^\r\n]*)`)
	// A flag that names a secret (bare or prefixed, such as --github-token),
	// and the space or line break after it: --password x, -token "x y".
	// Boolean flags ending in a secret word (such as --skip-password) also
	// hide what follows, a cost taken knowingly as with unexpected_token:
	// above. A flag starts a word: the -api-key of x-api-key is no flag.
	// namedSpans hides what follows it, as it does after a name.
	flag = regexp.MustCompile(`(?i)(?:^|\s)(` + secretFlag + `\s+)\S`)
	// The same flag as one argument of a command printed with each argument
	// in quotes (argOpen, argClose), the arguments apart by white space or a
	// comma (argSep), and its value the next quoted argument. The value must
	// be quoted too: "option '--token' is required" is a message about a
	// flag and stays. Groups: the flag's opening backslashes and quote (1,
	// 2), its closing ones (3, 4), the separator (5), and the value's opening
	// backslashes and quote (6, 7).
	quotedFlag = regexp.MustCompile(`(?i)` + argOpen + secretFlag + argClose + `(` + argSep + `)` + argOpen)
	// A quoted argument that is another option, not a value: one or two
	// dashes and small-letter words joined by - or _, then "=" or the
	// argument's end. "one of '--token', '--password' is required" and
	// '--token', '-password' stay; "--FAKEvalue", "--abc123", "-", "--" and
	// "--fake'FAKEvalue" are values, and hidden. Groups: the opening
	// backslashes and quote (1, 2), the closing ones (3, 4) when it ends
	// there.
	nextFlag = regexp.MustCompile(`^` + argOpen + `--?[a-z]+(?:[-_][a-z]+)*(?:=|` + argClose + `)`)
	// The password in a URL: scheme://user:password@host, as Go's url.Parse
	// splits it: the user runs to the first : and may hold an @ (an e-mail,
	// user@tenant) or be empty (redis://:password@host); the password runs
	// to the last @ before the host. A / ? or # ends the part before the
	// host, so an @ in a path, query or fragment is not taken for it.
	inURL = regexp.MustCompile(`(://[^\s/:?#]*:)[^\s/?#]+@`)
	// The word after Bearer or Basic, as a header writes them, matched in
	// any case; how much of it is hidden is read in hide. The space after
	// the scheme may be a no-break space, which some loggers write for one.
	// A labelled scheme ("Authorization: bearer ...") is also hidden by the
	// named and header rules to the end of its text.
	scheme = regexp.MustCompile(`(?i)\b(bearer|basic)[ \t\x{a0}]+\\?["']?([A-Za-z0-9._~+/=-]+)`)
	// A shared access signature in a query string (Azure's sig=, #233):
	// the value after ?sig= or &sig=, to the next & or the end of the URL,
	// the & written as &amp; (Azure's XML errors) or \u0026 (Go's JSON
	// encoder) too. Only a query parameter named exactly sig counts:
	// ?signal= and design= are not it, and a sig= outside a query is a
	// word. The value ends at a # (a fragment) or a backslash too: a signature is
	// percent-encoded base64 and has none.
	querySig = regexp.MustCompile(`(?i)(?:[?&]|&amp;|\\u0026)sig=([^&\s"'<>#\\]+)`)
)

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
// none. A line break stays one (\n and \r, written as \u000a or %0D too),
// so a rule that reads lines (headerLine) or stops at one (scheme) reads
// what the unquoted text gives it; any other white space is a space. \n,
// \r, \t, \f and \v always write one; for \uXXXX and %XX unicode.IsSpace
// decides, so \u000a, \u00a0 and %0A count and \u201c and %2F do not.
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

// readings is the ways a rule reads s, n of them: as it is, and, where s
// holds one, with every escape that writes white space as that white space
// (spaceEscape), made as long as the escape with spaces, so a part found
// there is the same part of s. A key that began a line follows a letter or a
// digit where the line break is written as an escape, and a secret's place
// (after Bearer, a flag, a name) is no place where the space is; the second
// reading finds both, as the same text unquoted does. As it is alone finds a
// key the escape's own letter starts: a backslash, then npm_ or rk_live_.
// Every string of a kept body comes through here, so it is one pass over the
// bytes, and a text with no such escape has one reading and nothing on the
// heap.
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

// schemeWords are the words a diagnostic puts after Bearer or Basic, read in
// ErrorText only: the scheme's own nouns ("Basic authentication failed",
// "Bearer tokens are disabled") and the words that say what went wrong with
// it ("Bearer unsupported", "Basic realm=", "Bearer rejected"). With a word of
// letters under 8, they are the only values left there, and only in the
// forms the word rule leaves alone (schemeProse); every other value is a
// credential, whatever its length or letters. The list stays this short: a
// longer one would leave a credential of small letters that spells one of
// its words. "bearer" and "basic" themselves are prose when repeated as the
// scheme word ("Bearer Bearer <secret>"), so the credential after them is
// still hidden.
var schemeWords = map[string]bool{
	"required": true, "missing": true, "invalid": true, "expected": true, "expired": true,
	"unsupported": true, "supported": true, "rejected": true, "refused": true, "disabled": true,
	"enabled": true, "denied": true, "failed": true, "realm": true, "challenge": true,
	"scheme": true, "header": true,
	"auth":           true,
	"authentication": true,
	"authorization":  true,
	"authorisation":  true,
	"bearer":         true,
	"basic":          true,
	"credential":     true,
	"credentials":    true,
	"token":          true,
	"tokens":         true,
}

// String is s with every credential this process handled (Known), each of
// known, and anything that looks like a secret replaced by Marker. Every rule
// is matched on s as it is and the parts are replaced in one pass, so no rule
// hides less because another went first. known are values the caller knows
// are secret; one shorter than 6 bytes is not looked for, as it would hide
// ordinary words. String of its own result is that result.
func String(s string, known ...string) string { return hide(s, how{rest: rest}, known...) }

// ErrorText is String for text that says why something failed: it also hides
// the value after a secret flag in a command printed with its arguments in
// quotes (quotedFlag), and after Bearer or Basic it hides a credential of any
// length (the scheme rule). String leaves both alone, as it also decides
// whether a package or an integration's answer is taken, and a page of setup
// steps often holds "args": ["--api-key", "YOUR_KEY"].
func ErrorText(s string, known ...string) string {
	return hide(s, how{rest: rest, errorText: true}, known...)
}

// ErrorTextAtSeams is ErrorText of s, a text something unseen was taken out
// of, such as a terminal's colour codes: seams are the places in s, in
// order, where it was. Each seam may be read as nothing or as a space, and
// what ErrorText hides in any of those readings is hidden (seams.go). With
// no seam it is ErrorText, so a caller that takes such a text out first hides
// all that ErrorText hides, and in the same marks.
func ErrorTextAtSeams(s string, seams []int, known ...string) string {
	if s == "" {
		return s
	}
	return findAtSeams(s, seams, known...).apply(s, nil)
}

// how says how hide reads a text.
type how struct {
	// rest is the place of what follows a name that says a secret comes.
	rest func(text string, i int) (int, int)
	// values are the parts that are a whole value of JSON.
	values map[[2]int]bool
	// errorText says the text is error text (ErrorText).
	errorText bool
	// marked says the text marks its seams (seams.go): every expression is
	// read in its seam form, and every byte test reads a mark as a border.
	marked bool
}

// hide is s with what h's reading finds hidden.
func hide(s string, h how, known ...string) string {
	if s == "" {
		return s
	}
	return find(s, h, known...).apply(s, h.values)
}

// find is what hide hides in s.
func find(s string, h how, known ...string) spans {
	rest, errorText := h.rest, h.errorText
	re := func(r *regexp.Regexp) *regexp.Regexp { return seamOf(r, h.marked) }
	var sp spans
	Known.replacer().find(s, h.marked, sp.add)
	if len(known) > 0 {
		nested(s, true, func(text string, add func(i, j int)) {
			// A seam inside a value is read as nothing: no value is
			// looked for with white space put in.
			p := unmark(text)
			add = p.adder(add)
			for _, k := range known {
				if len(k) < 6 {
					continue
				}
				// Every place, those that overlap too: one JSON's own quote
				// cuts is left out later (placed).
				for off := 0; ; off++ {
					i := strings.Index(p.s[off:], k)
					if i < 0 {
						break
					}
					off += i
					add(off, off+len(k))
				}
			}
		}, sp.add)
	}
	for _, m := range re(inURL).FindAllStringSubmatchIndex(s, -1) {
		sp.add(m[3], m[1]-1) // after "://user:", before the "@"
	}
	for _, m := range re(querySig).FindAllStringSubmatchIndex(s, -1) {
		sp.add(m[2], m[3]) // the value of sig
	}
	pemEnds(s, h.marked, sp.add)
	// The shapes and the rules that know a secret by its place read s every
	// way it reads (readings). inURL does not: white space only ends a URL,
	// so no escape hides one from it.
	texts, n := readings(s)
	for _, text := range texts[:n] {
		hints := unmarked(text)
		sch := re(scheme)
		for _, loc := range allStarts(sch, text) {
			m := sch.FindStringSubmatchIndex(text[loc[0]:loc[1]])
			if m == nil {
				continue
			}
			a, b := loc[0]+m[4], loc[0]+m[5]
			if !errorText {
				// String and Text also decide whether a package or an
				// integration's answer is refused, so they keep 0.7.8's
				// rule: a value under 8 bytes, or a word of letters under
				// 16, is no credential ("Basic required", "Bearer tokens").
				// They read no seams.
				w := text[a:b]
				if len(w) < 8 || isWord(w) && len(w) < 16 {
					continue
				}
				sp.add(a, b)
				continue
			}
			basic := unmarked(text[loc[0]+m[2]:loc[0]+m[3]]) == "basic"
			schemeValue(text, a, b, basic, sp.add)
		}
		for _, sh := range Shapes {
			if !sh.mayMatch(hints) {
				continue
			}
			r := re(sh.re)
			if sh.re == jwt {
				jwtSpans(r, text, sp.add)
				continue
			}
			if sh.glued {
				for _, m := range allStarts(r, text) {
					sp.add(keyStart(text, m[0]), m[1])
				}
				continue
			}
			if sh.re == pemKey && h.marked {
				pemSpans(r, text, sp.add)
				continue
			}
			// A match wordEnd refuses holds no key that starts inside it: one
			// would follow a letter or a digit of it.
			for _, m := range r.FindAllStringIndex(text, -1) {
				if sh.wordEnd(text, m[1]) {
					sp.add(keyStart(text, m[0]), m[1])
				}
			}
		}
		// What follows a label, a flag or a header name is hidden as far as
		// rest says: a value may run on over any number of lines.
		namedSpans(re(named), text, rest, sp.add)
		for _, m := range re(headerLine).FindAllStringSubmatchIndex(text, -1) {
			if SecretName(unmarked(text[m[2]:m[3]])) {
				sp.add(rest(text, m[4]))
			}
		}
		namedSpans(re(flag), text, rest, sp.add)
		if errorText {
			quotedSpan(text, h.marked, rest, sp.add)
		}
	}
	return sp
}

// jwt is the JWT row's shape.
var jwt = regexp.MustCompile(`(?:\b|_)e[wy][A-Za-z0-9_-]{8,}\.e[wy][A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*`)

// jwtSpans adds the place of every JWT in s, one that starts inside another
// included. A JWT-shaped fragment right before a real JWT takes the real
// one's header and claims as its own claims and signature, and a scan that
// goes on after the match would leave the real signature in the text. So the
// next search starts after the match's first dot: a JWT that starts before
// that dot ends where this one does, so nothing is missed. allStarts would
// read a long header again from each _ey in it, quadratic work; here each
// part between dots is read a few times at most.
func jwtSpans(re *regexp.Regexp, s string, add func(int, int)) {
	for off := 0; ; {
		m := re.FindStringIndex(s[off:])
		if m == nil {
			return
		}
		start := off + m[0]
		add(keyStart(s, start), off+m[1])
		off = start + strings.IndexByte(s[start:], '.') + 1
	}
}

// keyStart is where the key of a Shapes match at i begins: past the
// underscore a row's (?:\b|_) took, which is the text's, not the key's, so
// invalid_auth_xoxb-... is hidden as invalid_auth_[hidden] (#570). No key
// starts with an underscore.
func keyStart(s string, i int) int {
	if s[i] == '_' {
		return i + 1
	}
	return i
}

// allStarts is every place re matches in s, one match per start position,
// even one that starts inside another: FindAllStringIndex only resumes
// looking after the end of the match it kept, so when a shape's own body can
// glue onto another occurrence of its own prefix (found in review,
// 2026-12-14: a lookalike's fixed-width body can run on into a real token's
// own prefix and eat it), the real token right after is never looked for at
// its own start and is missed whole. Overlapping results are safe: spans.add
// merges them into the one Marker that covers both.
func allStarts(re *regexp.Regexp, s string) [][2]int {
	var out [][2]int
	for i := 0; i < len(s); {
		m := re.FindStringIndex(s[i:])
		if m == nil {
			break
		}
		if m[0] == 0 {
			out = append(out, [2]int{i, i + m[1]})
			i++
			continue
		}
		// No match starts anywhere in [i, i+m[0]): the leftmost search
		// from i already ruled those positions out.
		i += m[0]
	}
	return out
}

// rest is the place of the text from i to its end, or nothing when that is
// exactly Marker: hidden already, or when a JSON name's value starts at i and is
// empty (emptyValue).
func rest(s string, i int) (int, int) {
	if i >= len(s) || s[i:] == Marker || emptyValue(s, i) {
		return 0, 0
	}
	return i, len(s)
}

// emptyValue says the text from i is an empty string of compact JSON, the value of
// the quoted name before it, and that the value ends there: {"NAME":"" or ,"NAME":""
// and then a comma or a brace, with no white space. Any other text hides the rest. Such a name gives no secret, so what follows it is told by the other
// names and shapes. A text with a \u escape after it hides the rest all the same: a
// name may be spelled with one, and no name is read through it. AgentBus's own line that signs an agent's home in to claude
// holds such names, and is copied and run (harness.HomeLoginLine).
func emptyValue(s string, i int) bool {
	v, ok := strings.CutPrefix(s[i:], `""`)
	return ok && jsonNameEnd(s[:i]) && (strings.HasPrefix(v, ",") || strings.HasPrefix(v, "}")) && !strings.Contains(v, `\u`)
}

// jsonNameEnd says s ends with a whole name of compact JSON and its colon: a brace
// or a comma, then the name in quotes, of letters, digits, _ and - alone.
func jsonNameEnd(s string) bool {
	s, ok := strings.CutSuffix(s, `":`)
	if !ok {
		return false
	}
	q := strings.LastIndexByte(s, '"')
	if q < 1 || s[q-1] != '{' && s[q-1] != ',' {
		return false
	}
	name := s[q+1:]
	return name != "" && strings.Trim(name, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-") == ""
}

var (
	// pemKey is the PEM row's shape, pemEnd the END line it stops at.
	pemKey  = regexp.MustCompile(`(?s)-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----.*?(?:` + pemEndLine + `|\z)`)
	pemEnd  = regexp.MustCompile(pemEndLine)
	pemLine = regexp.MustCompile(`-----(BEGIN|END) ([A-Z0-9 ]+)-----`)
	// pemPrivate is the end of a private key's label.
	pemPrivate = regexp.MustCompile(`PRIVATE KEY(?: BLOCK)?\z`)
)

const pemEndLine = `-----END (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----`

// pemSpans calls add with each match of re, the PEM row's seam form, in s, a
// marked text. The row stops at the first END line, and a seam inside that
// line, read as a space, makes it none: then the key runs on to the next END
// line with no seam inside, or to the end of the text.
func pemSpans(re *regexp.Regexp, s string, add func(i, j int)) {
	ends := seamOf(pemEnd, true).FindAllStringIndex(s, -1)
	// sure[k] is where a key that reaches END line k ends in some reading:
	// the end of the first END line from k on with no seam inside.
	sure := make([]int, len(ends)+1)
	sure[len(ends)] = len(s)
	for k := len(ends) - 1; k >= 0; k-- {
		inner := strings.TrimRight(s[ends[k][0]:ends[k][1]], string(mark))
		if strings.IndexByte(inner, mark) < 0 {
			sure[k] = ends[k][1]
		} else {
			sure[k] = sure[k+1]
		}
	}
	for _, m := range re.FindAllStringIndex(s, -1) {
		k := sort.Search(len(ends), func(k int) bool { return ends[k][1] >= m[1] })
		j := m[1]
		if k < len(ends) && ends[k][1] == m[1] {
			j = sure[k]
		}
		add(m[0], j)
	}
}

// pemEnds calls add with each private key whose BEGIN was cut: from the end
// of the PEM line before its END line, or the start of the text, through its
// END line. After another private key's END line it starts on that line, so
// the two are one hidden part. One whose BEGIN is there is the Shapes rule's.
//
// In a marked text (isMarked) some readings change the lines: a seam in a
// line's dashes or its BEGIN or END, read as a space, makes it no PEM line,
// and one in its label may make it no private key's. So an END is a private
// key's when some reading of its label says so, and the cut key may start
// after any line before it that every line between can vanish from, or at
// the start of the text when all can. A BEGIN keeps a key from this rule
// only when it has no seam in its label: one with a seam that some reading
// makes a private key's is the Shapes rule's whole in that reading anyway.
func pemEnds(s string, isMarked bool, add func(i, j int)) {
	// from is where a cut key before the next line may start, -1 for
	// nowhere: the earliest such place among the lines it may follow.
	from := 0
	priv := seamOf(pemPrivate, isMarked)
	for _, m := range seamOf(pemLine, isMarked).FindAllStringSubmatchIndex(s, -1) {
		label := s[m[4]:m[5]]
		isPrivate := priv.MatchString(label)
		begin := unmarked(s[m[2]:m[3]]) == "BEGIN"
		if !begin && isPrivate && from >= 0 {
			add(from, m[1])
		}
		// Where a key after this line may start, if it stays a line.
		here := m[1]
		switch {
		case !begin && isPrivate:
			here = m[0]
		case begin && isPrivate && strings.IndexByte(label, mark) < 0:
			here = -1
		}
		// The line may vanish: a mark outside its label, before its end.
		fixed := s[m[0]:m[4]] + strings.TrimRight(s[m[5]:m[1]], string(mark))
		if strings.IndexByte(fixed, mark) < 0 || from < 0 || here >= 0 && here < from {
			from = here
		}
	}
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

// challengeParams are the names of a challenge's parameters the RFCs define
// for the schemes and their errors: RFC 7235 (realm), 7617 (Basic: charset),
// 7616 (Digest's challenge: domain, nonce, opaque, stale, algorithm, qop,
// userhash), 6750 (Bearer: scope, error, error_description, error_uri) and
// 9728 (resource_metadata).
var challengeParams = map[string]bool{
	"realm": true, "charset": true, "domain": true, "nonce": true, "opaque": true,
	"stale": true, "algorithm": true, "qop": true, "userhash": true, "scope": true,
	"error": true, "error_description": true, "error_uri": true, "resource_metadata": true,
}

// maxParam is the longest name of challengeParams and schemeWords.
const maxParam = len("resource_metadata")

// authParam says w, a value after a scheme, is a parameter of a challenge:
// one of challengeParams, then "=", as in Bearer error="invalid_token" or
// Basic realm=api. Any other name before "=" is a value, and is hidden: a
// credential of base64 ends in "=" as its padding.
func authParam(w string) bool {
	name, _, ok := strings.Cut(w, "=")
	return ok && challengeParams[name]
}

// schemeProse says w is one of the scheme's own prose words (schemeWords) in
// a form the word rule already left alone: small letters, or a capital first
// and the rest small. Any other casing is hidden as before, so the exception
// does not widen to AUTHENTICATION or aUTHENTICATION, forms no diagnostic
// writes. w is read with its padding: "unsupported=" is no word.
func schemeProse(w string) bool {
	return isWord(w) && schemeWords[strings.ToLower(w)]
}

// schemeValue calls add with what ErrorText hides of the value after a scheme
// word, text[a:b] (basic says the scheme was written "basic"), as hide's
// readings decide it. A seam inside the value is read as nothing, or as a
// space that ends it there: each place it may end is read, and what any of
// them hides is hidden. The value so far is kept as it goes, so that costs
// one pass.
func schemeValue(text string, a, b int, basic bool, add func(i, j int)) {
	var head []byte    // the value's first bytes, marks left out
	n, word := 0, true // its length; whether it is a word (isWord)
	for k := a; k <= b; k++ {
		if (k == b || text[k] == mark) && n > 0 {
			w := ""
			if n <= maxParam {
				w = string(head)
			}
			switch {
			case n <= maxParam && authParam(w):
				// Bearer error="invalid_token", Basic realm="api".
			case n <= maxParam && schemeProse(w):
				// The value itself is prose (authentication, tokens, etc.):
				// left as it is, unless a credential follows it on the same
				// line (afterProse).
				afterProse(text, k, add)
			case word && n < 8:
				// A short ordinary word (letters only, under 8) after the
				// scheme is not a credential: "Bearer or Basic", "Bearer
				// header missing". Anything else -- mixed case, digits,
				// symbols, or a long pure-letter run -- is hidden.
			case basic && word && n < 16:
				// Lowercase "basic" is ordinary English as often as it is
				// an auth scheme ("a basic requirement", "basic validation
				// failed"). Long pure-letter runs and mixed-case or digit
				// values are still hidden.
			default:
				add(a, k)
			}
		}
		if k == b || text[k] == mark {
			continue
		}
		c := text[k]
		if !(c >= 'a' && c <= 'z' || n == 0 && c >= 'A' && c <= 'Z') {
			word = false
		}
		if n < maxParam+1 {
			head = append(head, c)
		}
		n++
	}
}

// afterProse calls add with the place of the token after a prose word ending
// at i, when that token is no ordinary word: "Basic authentication
// dXNlcjpwYXNzd29yZA==" hides only the credential, "Basic authentication
// failed" stays whole. The word test is the old one (isWord under 16
// letters): here it only spares the English that follows the prose word, so a
// word-shaped second token stays ambiguous, as it was before #252. A token
// on the next line is not a credential after the scheme, as in the scheme
// rule itself. A seam is a space between the two, or inside the token is read
// as nothing or as a space that ends it, each place it may end read.
func afterProse(s string, i int, add func(a, b int)) {
	j := i
	for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == mark) {
		j++
	}
	if j == i {
		return // no separator on this line
	}
	n, word, digits, slash, end := 0, true, true, false, -1
	for k := j; ; k++ {
		stop := k == len(s) || !(tokenByte(s[k]) || s[k] == mark)
		if (stop || s[k] == mark) && n > 0 {
			// Don't hide the English that follows ("authentication
			// failed"), URL paths or HTTP status codes after prose words:
			// "Basic auth /v1/users failed" keeps the path, "Basic
			// authentication 401" keeps the status. A slash anywhere else
			// (ab/cd123) or a longer run of digits (12345678) is still a
			// credential.
			if !(word && n < 16) && !slash && !(digits && n <= 3) {
				end = k
			}
		}
		if stop {
			break
		}
		c := s[k]
		if c == mark {
			continue
		}
		if n == 0 {
			slash = c == '/'
		}
		if !(c >= 'a' && c <= 'z' || n == 0 && c >= 'A' && c <= 'Z') {
			word = false
		}
		if c < '0' || c > '9' {
			digits = false
		}
		n++
	}
	if end > j {
		add(j, end)
	}
}

// tokenByte says c may be part of the value after a scheme (the scheme rule's
// class).
func tokenByte(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' ||
		c == '.' || c == '_' || c == '~' || c == '+' || c == '/' || c == '=' || c == '-'
}

// namedSpans calls add with the place of what follows each match of re, a
// secret's name and separator or its flag (group 1): the rest of the text (rest),
// whatever its shape. No reading of the value decides where a
// secret ends: it only hides more, and only in error text.
func namedSpans(re *regexp.Regexp, s string, rest func(string, int) (int, int), add func(i, j int)) {
	for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
		add(rest(s, m[3]))
	}
}

// quotedSpan calls add with the place of what follows the first quoted secret
// flag that has a value, to the end of the text, as namedSpans does. After a
// flag that another flag follows it looks again from that one. isMarked says
// s marks its seams.
func quotedSpan(s string, isMarked bool, rest func(string, int) (int, int), add func(i, j int)) {
	qf, nf := seamOf(quotedFlag, isMarked), seamOf(nextFlag, isMarked)
	for i := 0; i < len(s); {
		m := qf.FindStringSubmatchIndex(s[i:])
		if m == nil {
			return
		}
		at := i
		if !sameQuote(s, at+m[2], at+m[4], at+m[6], at+m[8]) {
			i = at + m[0] + 1 // not one argument: look again from the next byte
			continue
		}
		i = at + m[11] // the value's start, after the separator
		if !isFlag(nf, s, i) {
			add(rest(s, i))
			return
		}
	}
}

// sameQuote says the argument that opens with backslashes s[o:q] and the
// quote at q ends at the one that closes with s[c:e] and the quote at e: the
// same quote, escaped as many times. A seam in the opening backslashes read
// as a space starts the argument after it, so a count after any of them
// counts too; in the closing ones it would part the argument from its end.
func sameQuote(s string, o, q, c, e int) bool {
	if s[q] != s[e] {
		return false
	}
	closing := strings.Count(s[c:e], `\`)
	n := 0
	for k := q - 1; k >= o; k-- {
		if s[k] == mark {
			if n == closing {
				return true
			}
			continue
		}
		n++
	}
	return n == closing
}

// isFlag says the quoted argument at i in s is another option (nextFlag, nf
// its form for s), in every reading of s: a seam inside it, read as a space,
// would make it a value.
func isFlag(nf *regexp.Regexp, s string, i int) bool {
	m := nf.FindStringSubmatchIndex(s[i:])
	// A mark after its end, which the form may take in, is outside it.
	if m == nil || strings.IndexByte(strings.TrimRight(s[i+m[2]:i+m[1]], string(mark)), mark) >= 0 {
		return false
	}
	if m[6] < 0 {
		return true // "--name=..."
	}
	return s[i+m[4]] == s[i+m[8]] && m[3]-m[2] == m[7]-m[6]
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
