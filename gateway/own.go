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
	"github.com/staysup/agentbus/tokenshape"
	"net/http"
	"net/url"
	"strings"
)

// Why vendorGuard sent a request nowhere: fixed words, the same on every
// path to a vendor (the tool's own login, control's relay).
const (
	// vendorAgentBusToken: the request carries a token AgentBus minted.
	vendorAgentBusToken = "the call carries a token of AgentBus, and AgentBus never sends one to a vendor"
	// vendorNoCredential: the request needs a credential and carries none.
	vendorNoCredential = "the call carries no credential for the vendor, so AgentBus did not send it"
	// vendorUnreadable: a query part is escaped deeper than tokenshape.MaxEscapeDepth,
	// so it cannot be known to hold no token.
	vendorUnreadable = "the call's query is escaped too deeply to read, so AgentBus did not send it"
)

// vendorGuard is the last hop of every request a gateway sends. It holds
// one rule: a token AgentBus minted (tokenshape.Is) never reaches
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
//     tokenshape's prefixes, or it is sent nowhere (a main token made before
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
	// A relayed call with a Send carries no credential yet: the store puts
	// it on the copy it sends (credentials.Call), and refuses to send one
	// without it, so it is not asked for here.
	rl := relayedOf(ctx)
	sends := rl != nil && rl.Send != nil
	needs := ok && !ex.call.NoCredential && !(rl != nil && rl.NoCredential) && !sends && (own || rl != nil || credOf(ctx) != nil)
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
// Each credential it carries is asked of tokenshape.Carries, the one answer
// to whether a credential carries a token AgentBus minted.
func vendorRefused(req *http.Request, needsCredential bool) string {
	raws, readable := credentialRaws(req.Header, req.URL.RawQuery)
	if !readable {
		return vendorUnreadable
	}
	for _, v := range raws {
		if tokenshape.Carries(v) {
			return vendorAgentBusToken
		}
	}
	if needsCredential && !carriesCredential(req.Header, req.URL.RawQuery) {
		return vendorNoCredential
	}
	return ""
}

// credentialRaws is every credential h and rawQuery carry, as sent: each
// value of a header secretName marks, whole (a cookie's name and a scheme
// too, review r4), and each value of a query parameter secretName marks.
// The query is read from its raw text, split at '&' and ';', each name
// decoded at every valid escape (tokenshape.Unescape), so a part url.Query
// would drop is read too. A name that cannot be read whole may be a
// credential's: its value is taken as one, so redaction learns it and the
// guard reads it (review r6). readable is false when a name or a value of
// the query cannot be read whole.
func credentialRaws(h http.Header, rawQuery string) (raws []string, readable bool) {
	readable = true
	for name, vals := range h {
		if secretName(http.CanonicalHeaderKey(name)) {
			raws = append(raws, vals...)
		}
	}
	for _, part := range strings.FieldsFunc(rawQuery, func(r rune) bool { return r == '&' || r == ';' }) {
		name, v, _ := strings.Cut(part, "=")
		names, okName := tokenshape.Unescape(name)
		_, okValue := tokenshape.Unescape(v)
		if !okName || !okValue {
			readable = false
		}
		credential := !okName
		for _, n := range names {
			credential = credential || secretName(strings.ReplaceAll(n, "+", " "))
		}
		if credential {
			raws = append(raws, v)
		}
	}
	return raws, readable
}

// credentialValues is every value h and rawQuery carry as a credential, as
// redaction learns them: each credential of credentialRaws in every form
// tokenshape reads it (each unescaped layer, tokenshape.Forms of each), so
// one reader reads headers and the query (review r12); and each cookie's
// value besides, for Cookie and Set-Cookie (only the cookie-pair before
// the first ';', never Set-Cookie attributes).
func credentialValues(h http.Header, rawQuery string) (out []string, readable bool) {
	raws, readable := credentialRaws(h, rawQuery)
	for _, v := range raws {
		layers, _ := tokenshape.Unescape(v)
		for _, l := range layers {
			out = append(out, tokenshape.Forms(l)...)
		}
	}
	cookie := func(c string) {
		if _, cv, ok := strings.Cut(c, "="); ok {
			if cv = strings.Trim(strings.TrimSpace(cv), `"`); cv != "" {
				cvLayers, _ := tokenshape.Unescape(cv)
				out = append(out, cvLayers...)
			}
		}
	}
	for name, vals := range h {
		switch http.CanonicalHeaderKey(name) {
		case "Cookie":
			for _, v := range vals {
				for _, c := range strings.Split(v, ";") {
					cookie(c)
				}
			}
		case "Set-Cookie":
			for _, v := range vals {
				pair, _, _ := strings.Cut(v, ";")
				cookie(pair)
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
		layers, _ := tokenshape.Unescape(cv)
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
				layers, _ := tokenshape.Unescape(v)
				for _, l := range layers {
					out = append(out, credentialPair{name, l, ':'})
				}
			}
		}
	}
	for _, part := range strings.FieldsFunc(rawQuery, func(r rune) bool { return r == '&' || r == ';' }) {
		name, v, _ := strings.Cut(part, "=")
		names, _ := tokenshape.Unescape(name)
		vals, _ := tokenshape.Unescape(v)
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
		n, _ := tokenshape.Unescape(name)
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
		ex.signin, ex.secret = rl.Signin, rl.Secret
	} else if c := credOf(r.Context()); c != nil {
		ex.signin = c.signin
	} else if si, ok := ownOf(r.Context()); ok {
		ex.signin, ex.own = si, true
	}
}
