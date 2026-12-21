package gateway

// A turn on its tool's own login: the tool's own credential, on its own
// machine, goes from the agent through this gateway to the vendor and nowhere
// else, and this gateway records the call (0.6.11, design section 5.1). A
// turn on a key goes on as before: its calls carry the turn's stand-in to
// control's relay, which adds the key and records them (relayed.go). One rule
// per call, by the turn its path names (Credential.Own): so no call is
// recorded twice or not at all. The runner forwards an own-login turn's
// calls to control with the turn's record (runner/record.go).
//
// Only a call the adapter records goes on (recorded.go): any other is
// refused, sent nowhere and recorded as call.refused, as on control's relay.
// A call is held open before the gateway asks whether its turn is on its own
// login (serve), so the runner can close the vendor to a turn whose agent
// ended and then settle it, and no call slips between the two. A probe of
// the run (claude's quota check) has no turn and names the run instead
// (event.Event Run), so it goes with the run's record too.
//
// The agent's credential is remembered before anything of the call is kept
// or recorded (serve, rememberCredentials), and no header reaches an event, as
// on every call. It goes only to the vendor's fixed address the gateway was
// given (SetOwnLogin), never to control.

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
)

// The prefixes of the tokens AgentBus mints, owned here: each place that
// mints one names its constant, so tokenPrefixes is every one. None is ever
// a vendor's credential, so none is ever sent to one (vendorGuard). A main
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

var tokenPrefixes = []string{TokenPrefix, StandInPrefix, TurnTokenPrefix, TurnsTokenPrefix, EnrollTokenPrefix, PersonTokenPrefix, OpenProofPrefix}

// IsAgentBusToken says v is a token AgentBus minted: it starts with one of
// tokenPrefixes.
func IsAgentBusToken(v string) bool {
	for _, p := range tokenPrefixes {
		if strings.HasPrefix(v, p) {
			return true
		}
	}
	return false
}

// Why vendorGuard sent a request nowhere: fixed words, the same on every
// path to a vendor (the tool's own login, control's relay).
const (
	// vendorAgentBusToken: the request carries a token AgentBus minted.
	vendorAgentBusToken = "the call carries a token of AgentBus, and AgentBus never sends one to a vendor"
	// vendorNoCredential: the request needs a credential and carries none.
	vendorNoCredential = "the call carries no credential for the vendor, so AgentBus did not send it"
	// vendorUnreadable: a query part is escaped deeper than maxEscapeDepth,
	// so it cannot be known to hold no token.
	vendorUnreadable = "the call's query is escaped too deeply to read, so AgentBus did not send it"
)

// vendorGuard is the last hop of every request a gateway sends. It holds
// one rule: a token AgentBus minted with one of tokenPrefixes never reaches
// a vendor as a credential.
// A credential is a value credentialValues reads: a header or query
// parameter whose name secretName marks, in any scheme or list form. The
// same list is what redaction learns before a call is kept
// (rememberCredentials): each value, and each token in it as written there
// (without a trailing '.', '_' or '-' too). A token the body writes in any
// other form is not hidden by it.
//
// What it guarantees, for a request whose next hop is a vendor (toVendor),
// read as it leaves, after the proxy dropped its hop-by-hop headers (those
// Connection names too) and the gateway set its credential (Rewrite,
// control's key on the relay):
//
//   - no credential value holds a token of AgentBus with one of
//     tokenPrefixes, or it is sent nowhere (a main token made before
//     0.6.15 has none, so it is not seen);
//   - where AgentBus answers for the credential (the tool's own login, the
//     relay, a credential of control's) and the call takes one, it carries
//     one, or it is sent nowhere;
//   - it carries no trailers: they come after the body, so after any check,
//     and no vendor API reads them.
//
// It promises nothing of what the transport adds after it (a
// Proxy-Authorization from the environment's proxy URL), nor of other
// headers, header names, the path or the body:
// the conversation is the agent's own content, hidden in the record by
// redaction. A refused request fails with errVendorRefused.
type vendorGuard struct {
	g    *Gateway
	next http.RoundTripper
}

// errVendorRefused is the error of a request vendorGuard did not send; why
// is fixed wording.
type errVendorRefused struct{ why string }

func (e *errVendorRefused) Error() string { return e.why }

func (t vendorGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	if !t.g.toVendor(ctx) {
		return t.next.RoundTrip(req)
	}
	out := req.Clone(ctx)
	out.Trailer = nil
	out.Header.Del("Trailer")
	_, own := ownOf(ctx)
	ex, ok := ctx.Value(exchangeKey{}).(*exchange)
	needs := ok && !ex.call.NoCredential && (own || relayedOf(ctx) != nil || credOf(ctx) != nil)
	if why := vendorRefused(out, needs); why != "" {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, &errVendorRefused{why: why}
	}
	return t.next.RoundTrip(out)
}

// toVendor says a request with ctx goes to a vendor from this gateway, and
// not to control's relay: on its tool's own login, relayed by control, or
// on a gateway with no relay after it. It is Rewrite's own test of the next
// hop.
func (g *Gateway) toVendor(ctx context.Context) bool {
	_, own := ownOf(ctx)
	return !(g.sendExchange && relayedOf(ctx) == nil && !own)
}

// vendorRefused is why req, as it would leave, may not go to a vendor, or "".
func vendorRefused(req *http.Request, needsCredential bool) string {
	vals, readable := credentialValues(req.Header, req.URL.RawQuery)
	if !readable {
		return vendorUnreadable
	}
	for _, v := range vals {
		if len(agentBusTokens(v)) > 0 {
			return vendorAgentBusToken
		}
	}
	if needsCredential && !carriesCredential(req.Header, req.URL.RawQuery) {
		return vendorNoCredential
	}
	return ""
}

// credentialValues is every value h and rawQuery carry as a credential: each
// value of a header secretName marks, whole, its scheme and a cookie's name
// too, so no token passes as either (review r4); each cookie's value besides,
// for Cookie and Set-Cookie (only the cookie-pair before the first ';', never
// Set-Cookie attributes); and each value of a query parameter secretName marks. The query is read from its
// raw text, split at '&' and ';', name and value decoded at every valid
// escape (unescapeLayers), so a part url.Query would drop is read too.
func credentialValues(h http.Header, rawQuery string) (out []string, readable bool) {
	readable = true
	for name, vals := range h {
		name = http.CanonicalHeaderKey(name)
		if !secretName(name) {
			continue
		}
		for _, v := range vals {
			// The whole value, so a cookie's name is read too (review r4),
			// and percent-decoded as a query is, so one reader reads both
			// (review r12). A vendor decodes no header, so one escaped too
			// deeply is read as far as it goes, not refused.
			layers, _ := unescapeLayers(v)
			for _, l := range layers {
				out = append(out, valueForms(l)...)
			}
			switch name {
			case "Cookie":
				// Each cookie's value, for redaction; quoted per RFC 6265.
				for _, c := range strings.Split(v, ";") {
					if _, cv, ok := strings.Cut(c, "="); ok {
						if cv = strings.Trim(strings.TrimSpace(cv), `"`); cv != "" {
							cvLayers, _ := unescapeLayers(cv)
							out = append(out, cvLayers...)
						}
					}
				}
			case "Set-Cookie":
				// Only the cookie-pair before the first ';': later parts are
				// attributes (Path, Domain, Expires, SameSite), not credentials.
				pair, _, _ := strings.Cut(v, ";")
				if _, cv, ok := strings.Cut(pair, "="); ok {
					if cv = strings.Trim(strings.TrimSpace(cv), `"`); cv != "" {
						cvLayers, _ := unescapeLayers(cv)
						out = append(out, cvLayers...)
					}
				}
			}
		}
	}
	for _, part := range strings.FieldsFunc(rawQuery, func(r rune) bool { return r == '&' || r == ';' }) {
		name, v, _ := strings.Cut(part, "=")
		names, okName := unescapeLayers(name)
		vals, okValue := unescapeLayers(v)
		if !okName || !okValue {
			readable = false
		}
		// A name that cannot be read whole may be a credential's: its value
		// is read as one, so redaction learns it before the call is kept
		// and the guard refuses it (review r6).
		credential := !okName
		for _, n := range names {
			credential = credential || secretName(strings.ReplaceAll(n, "+", " "))
		}
		if credential {
			for _, d := range vals {
				out = append(out, valueForms(d)...)
			}
		}
	}
	return out, readable
}

// credentialPair is a credential's value with the name it was sent under,
// and the separator between them: '=' for a cookie pair or a query
// parameter, ':' for a header.
type credentialPair struct {
	name, value string
	sep         byte
}

// credentialPairs are the values credentialValues reads, each with its name
// (redact.Set.RememberPair): every cookie pair of Cookie, the first of each
// Set-Cookie, every other credential header's value after its scheme, and
// every value of a credential query parameter. Each value as far as it
// unescapes, as credentialValues reads it.
func credentialPairs(h http.Header, rawQuery string) []credentialPair {
	var out []credentialPair
	cookie := func(c string) {
		n, cv, ok := strings.Cut(c, "=")
		n, cv = strings.TrimSpace(n), strings.Trim(strings.TrimSpace(cv), `"`)
		if !ok || n == "" || cv == "" {
			return
		}
		layers, _ := unescapeLayers(cv)
		for _, l := range layers {
			out = append(out, credentialPair{n, l, '='})
		}
	}
	for name, vals := range h {
		name = http.CanonicalHeaderKey(name)
		if !secretName(name) {
			continue
		}
		for _, v := range vals {
			switch name {
			case "Cookie":
				for _, c := range strings.Split(v, ";") {
					cookie(c)
				}
			case "Set-Cookie":
				pair, _, _ := strings.Cut(v, ";")
				cookie(pair)
			default:
				layers, _ := unescapeLayers(v)
				for _, l := range layers {
					out = append(out, credentialPair{name, l, ':'})
				}
			}
		}
	}
	for _, part := range strings.FieldsFunc(rawQuery, func(r rune) bool { return r == '&' || r == ';' }) {
		name, v, _ := strings.Cut(part, "=")
		names, _ := unescapeLayers(name)
		vals, _ := unescapeLayers(v)
		for _, n := range names {
			n = strings.ReplaceAll(n, "+", " ")
			if !secretName(n) {
				continue
			}
			for _, d := range vals {
				out = append(out, credentialPair{n, d, '='})
			}
		}
	}
	return out
}

// valueForms is v as a credential is read wherever it is carried, header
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
// password. A token's prefix inside other decoded text (a JWT's
// "abs_docs@example.com") is not one (review r11).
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
func valueForms(v string) []string {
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
// (valueForms).
func runTokens(run string) []string {
	var out []string
	for d := 0; d < 4 && d < len(run); d++ {
		b, err := base64.RawStdEncoding.DecodeString(run[d:])
		if err != nil {
			continue
		}
		for _, f := range strings.Split(string(b), ":") {
			f = strings.TrimRight(f, "._-")
			if IsAgentBusToken(f) && strings.IndexFunc(f, notTokenRune) < 0 {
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
		if te := max(trimmed, a); hasTokenPrefix(d[a:te]) && runEnd[a] >= te {
			out = append(out, string(d[a:te]))
			done = end
		}
	}
	return out
}

// hasTokenPrefix is IsAgentBusToken of b, read in place.
func hasTokenPrefix(b []byte) bool {
	for _, p := range tokenPrefixes {
		if len(b) >= len(p) && string(b[:len(p)]) == p {
			return true
		}
	}
	return false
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

// maxEscapeDepth is how many times unescapeLayers decodes. A real key is
// escaped once at most; a deeper one is refused, never sent unread, and the
// limit keeps the work linear in the value (review r6: one pass per layer
// was quadratic).
const maxEscapeDepth = 8

// unescapeLayers is s and each form of it one more pass of %XX decoding
// gives, until a pass changes nothing; a bad escape is kept as it is
// (url.PathUnescape gives up on the whole of s at one, and url.Query drops
// the part that holds it, yet both leave as sent: review r2). Every layer is
// read, since a vendor may decode any number of times: once, most often.
// '+' is left as it is: as a space it would break base64 one layer down
// (review r8). ok is false when the last layer still holds an escape after
// maxEscapeDepth passes: s cannot be read whole.
func unescapeLayers(s string) (layers []string, ok bool) {
	layers = []string{s}
	for range maxEscapeDepth {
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

// agentBusTokens is each token AgentBus minted in s: s is read in pieces
// split at every character no such token holds, and a piece is one when it
// starts with one of tokenPrefixes. So no scheme or list hides one, and a
// vendor's own token with a prefix inside it is not one. A piece that ends
// in '.', '_' or '-' is given without them too: they are also punctuation,
// and the token itself may stop before them (review r4: "T." in a header,
// "T" in the body).
func agentBusTokens(s string) []string {
	var out []string
	for _, piece := range strings.FieldsFunc(s, notTokenRune) {
		if IsAgentBusToken(piece) {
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

// carriesCredential says h holds a credential in one of credentialHeaders,
// or rawQuery in a parameter secretName marks.
// Authorization holds a scheme and then the credential (RFC 9110 11.6.2),
// so a scheme alone ("Bearer", "Token", "Basic") is none; any other holds
// the credential alone, so any value is one.
func carriesCredential(h http.Header, rawQuery string) bool {
	for _, name := range credentialHeaders {
		for _, v := range h.Values(name) {
			n := len(strings.Fields(v))
			if name == "Authorization" && n >= 2 || name != "Authorization" && n >= 1 {
				return true
			}
		}
	}
	// Or a credential in the query with a value, as Google's ?key= (review
	// r12: a call that sent its key there alone was refused).
	for _, part := range strings.FieldsFunc(rawQuery, func(r rune) bool { return r == '&' || r == ';' }) {
		name, v, _ := strings.Cut(part, "=")
		n, _ := unescapeLayers(name)
		if v != "" && secretName(n[len(n)-1]) {
			return true
		}
	}
	return false
}

// SetOwnLogin makes the gateway send each call of a turn on its tool's own
// login (Credential.Own) to vendor, the vendor's own address, in place of
// the upstream it was made with. Call it before serving. A gateway with
// none sends no call there: a call of such a turn must then carry a
// stand-in, which it has none of, and is refused (Credential.Turn).
func (g *Gateway) SetOwnLogin(vendor *url.URL) {
	if vendor != nil {
		rememberCredentials(nil, vendor.RawQuery)
	}
	g.own = vendor
}

type ownKey struct{}

// ownOf is the plan of a call on its tool's own login, and whether it is
// one.
func ownOf(ctx context.Context) (Signin, bool) {
	si, ok := ctx.Value(ownKey{}).(Signin)
	return si, ok
}

// ownTurn says the turn a call's path names is on its tool's own login, and
// whose plan that is. Only a run turn's call can be, and only on a gateway
// that has the vendor's address.
func (g *Gateway) ownTurn(session, turn string) (Signin, bool) {
	if g.own == nil || g.credential.Own == nil || turn == "" {
		return Signin{}, false
	}
	return g.credential.Own(session, turn)
}

// signinOf sets ex's plan and whether it is on the tool's own login, from
// what r's call carries: control's relay's, control's credential's, or the
// own-login turn's.
func (g *Gateway) signinOf(ex *exchange, r *http.Request) {
	if rl := relayedOf(r.Context()); rl != nil {
		ex.signin = rl.Signin
	} else if c := credOf(r.Context()); c != nil {
		ex.signin = c.signin
	} else if si, ok := ownOf(r.Context()); ok {
		ex.signin, ex.own = si, true
	}
}
