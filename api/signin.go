package api

// The one-time sign-in link. agentbus up prints
// http://127.0.0.1:<port>/?t=<code>. agentbus open prints and opens a new one
// for the running service, through its socket in the data folder
// (cmd/agentbus, opensock.go), which needs no key. POST
// /api/v0/signin/codes makes one with an API key. The cockpit, served from
// that same address, sends the code once to POST /api/v0/signin and gets an
// API key of its own back, so nobody pastes a key. Control keeps no key's
// value (0.6.15), so each sign-in makes a key named after its browser and
// the day (signInKeyName), the same kind as every other, through the one
// function that makes keys (newKey). It holds its maker's key in a browser
// and nothing more (queue.CreateKey): a code a key made trades for a key that
// acts with that one, a code a turn made for one that acts with the turn's
// agent's key, and a code up or agentbus open made for one that acts with the root
// key. So signing in again, or revoking a browser's key, ends nothing. Past
// queue.MaxSignInKeys of the sign-in's keys, the one used longest ago is
// revoked. A code works once, for SignInTTL.
//
// Only the cockpit's own origin may use it. The route is answered before
// ServeHTTP's CORS step, so its reply never carries Access-Control-Allow-Origin
// and no preflight for it is answered: a page on another origin cannot read
// the token. It also refuses a request whose Origin is not this service's own
// address, or that a browser marks as cross-site, and it takes only
// application/json, which a page on another origin cannot send without a
// preflight.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// SignInPath is the route that trades a sign-in code for an API key.
const SignInPath = "/api/v0/signin"

// SignInCodesPath is the route that makes a new sign-in code, for
// a caller with an API key. agentbus open uses the service's socket instead
// (NewRecordedSignInCode), which needs no key.
const SignInCodesPath = "/api/v0/signin/codes"

// SignInTTL is how long a sign-in code works.
const SignInTTL = 10 * time.Minute

// maxCodes bounds the codes waiting at once; the oldest goes first.
const maxCodes = 32

// SignInRequest is POST /api/v0/signin's body.
type SignInRequest struct {
	Code string `json:"code" doc:"The code from the sign-in link's t parameter."`
}

// SignedIn is POST /api/v0/signin's reply.
type SignedIn struct {
	Token string `json:"token" doc:"The cockpit's own API key: send it as the bearer token on every other call. A key named after the browser and the day, such as cockpit, Chrome, Dec 9 (GET /api/v0/keys lists it). It acts with the key that made the code, or, from a link agentbus up or agentbus open made, with the root key: it may do what that key may, as that key is at each call, and what is made with it is made by that key."`
}

// SignInCode is POST /api/v0/signin/codes's reply.
type SignInCode struct {
	Code string `json:"code" doc:"A new one-time sign-in code: the t parameter of the cockpit's link, http://127.0.0.1:<port>/?t=<code>. It works once, for 10 minutes."`
}

// signIns are the codes not yet used, by their SHA-256.
type signIns struct {
	mu    sync.Mutex
	codes map[[32]byte]signInCode
}

// signInCode is a code's expiry and who made it.
type signInCode struct {
	exp time.Time
	// by made it: a key, or a Direct agent's turn; nil for up and agentbus
	// open's socket. The key a sign-in makes from it is made by the same
	// maker, so revoking that maker's tree reaches it (found in review,
	// 2026-12-10).
	by *queue.By
}

// NewSignInCode makes a new one-time code that no key made: it trades for a
// key that acts with the root key. Only its hash is kept.
func (a *API) NewSignInCode() string { return a.newCode(nil) }

// newCode makes a new one-time code, made by by. Only its hash is kept.
func (a *API) newCode(by *queue.By) string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	code := hex.EncodeToString(b)
	now := a.cfg.Now()
	a.signin.mu.Lock()
	defer a.signin.mu.Unlock()
	if a.signin.codes == nil {
		a.signin.codes = map[[32]byte]signInCode{}
	}
	var oldest [32]byte
	var oldestAt time.Time
	for k, c := range a.signin.codes {
		if !now.Before(c.exp) {
			delete(a.signin.codes, k)
			continue
		}
		if oldestAt.IsZero() || c.exp.Before(oldestAt) {
			oldest, oldestAt = k, c.exp
		}
	}
	if len(a.signin.codes) >= maxCodes {
		delete(a.signin.codes, oldest)
	}
	a.signin.codes[sha256.Sum256([]byte(code))] = signInCode{exp: now.Add(SignInTTL), by: by}
	return code
}

// newSignInCode answers POST /api/v0/signin/codes: a new code, as agentbus up
// makes at its start.
func (a *API) newSignInCode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	c := callerOf(r)
	var code string
	err := a.withLive(r, func() error {
		code = a.recordedCode(c.actor())
		return nil
	})
	if writeRevoked(w, err) {
		return
	}
	if err != nil {
		a.internal(w)
		return
	}
	writeJSON(w, http.StatusOK, SignInCode{Code: code})
}

// NewRecordedSignInCode is NewSignInCode, recorded as every other admin
// change of control's state is: what happened, never the code. agentbus
// open's socket calls it (cmd/agentbus, opensock.go).
func (a *API) NewRecordedSignInCode() string { return a.recordedCode(nil) }

// recordedCode is newCode, recorded with who made it, so the key a sign-in
// then makes traces back to it (found in review, 2026-12-09).
func (a *API) recordedCode(by *queue.By) string {
	if by != nil && by.Kind == event.ByPerson && by.KeyID == "" {
		by = nil // the person with no key: up, agentbus open's socket
	}
	code := a.newCode(by)
	a.changed(event.Event{Kind: event.SignInCodeMade, By: jobs.EventBy(by)}, "signin.code_made")
	return code
}

// take uses up code: true once, while it has not expired, with who made it.
func (a *API) take(code string) (signInCode, bool) {
	sum := sha256.Sum256([]byte(code))
	a.signin.mu.Lock()
	defer a.signin.mu.Unlock()
	c, ok := a.signin.codes[sum]
	if !ok {
		return signInCode{}, false
	}
	delete(a.signin.codes, sum)
	return c, a.cfg.Now().Before(c.exp)
}

// signIn answers POST /api/v0/signin. ServeHTTP calls it after the Host
// check and before CORS.
func (a *API) signIn(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		notAllowed(w, "POST")
		return
	}
	if !sameOrigin(r) {
		writeError(w, http.StatusForbidden, "a sign-in code is taken only from this service's own address")
		return
	}
	ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	if !strings.EqualFold(strings.TrimSpace(ct), "application/json") {
		writeError(w, http.StatusUnsupportedMediaType, "the body must be application/json")
		return
	}
	var req SignInRequest
	if !decodeObject(r, &req) || req.Code == "" {
		writeError(w, http.StatusBadRequest, "the body must be {\"code\": \"...\"}")
		return
	}
	taken, ok := a.take(req.Code)
	if !ok {
		writeError(w, http.StatusUnauthorized, "the sign-in code is wrong, used or expired; run agentbus open for a new link")
		return
	}
	if a.cfg.Keys == nil {
		writeError(w, http.StatusServiceUnavailable, noKeysHere)
		return
	}
	// by is the key or turn that made the code, so a key made from its code
	// acts with its key and goes with its tree; absent when up or agentbus
	// open's socket made the code (found in review, 2026-12-09 and
	// 2026-12-10).
	made, err := a.makeKey(signInKeyName(r.Header.Get("User-Agent"), a.cfg.Now()), true, taken.by, policy.Spec{})
	if errors.Is(err, queue.ErrMakerRevoked) {
		// The code's maker is below a revoked key (queue.Live): its codes
		// trade for nothing, one stored as the revoke landed included. A
		// maker turn that only stopped or finished ends nothing.
		writeError(w, http.StatusUnauthorized, "the sign-in code is wrong, used or expired; run agentbus open for a new link")
		return
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "the cockpit's key could not be made; revoke a key, or try again")
		return
	}
	writeJSON(w, http.StatusOK, SignedIn{Token: made.Key})
}

// cockpitKeyName names the keys the cockpit's sign-in makes when no browser
// is known.
const cockpitKeyName = queue.SignInKeyWord

// browsers are the browser names a sign-in's key may carry, in the order
// they are looked for: Edge and Opera also name Chrome, and Chrome names
// Safari. Only a word of this list leaves the header.
var browsers = []struct{ token, name string }{
	{"Edg", "Edge"}, {"OPR", "Opera"}, {"Firefox", "Firefox"}, {"Chrome", "Chrome"}, {"Safari", "Safari"},
}

// Every name a sign-in's key may get is a valid one.
func init() {
	for _, b := range browsers {
		if !queue.ValidKeyName(cockpitKeyName + ", " + b.name + ", Sep 30") {
			panic("api: a sign-in key's name is not a valid one")
		}
	}
}

// signInKeyName names a sign-in's key by its browser and the day: "cockpit,
// Chrome, Dec 9", or "cockpit, Dec 9" when no browser of the list is named.
// The browser is read from the User-Agent's product tokens (name/version,
// outside parentheses) only, and only as a fixed word of browsers: nothing
// of the header itself reaches the name.
func signInKeyName(ua string, now time.Time) string {
	day := now.Local().Format("Jan 2")
	products := map[string]bool{}
	depth := 0
	for _, f := range strings.Fields(ua) {
		open, closed := strings.Count(f, "("), strings.Count(f, ")")
		if depth == 0 && open == 0 {
			if name, _, ok := strings.Cut(f, "/"); ok {
				products[name] = true
			}
		}
		depth += open - closed
		if depth < 0 {
			depth = 0
		}
	}
	for _, b := range browsers {
		if products[b.token] {
			return cockpitKeyName + ", " + b.name + ", " + day
		}
	}
	return cockpitKeyName + ", " + day
}

// RunnerLoginPath is where a machine asks to join (agentbus join) and then
// reads how its request stands. It takes no token, so ServeHTTP answers it
// before its CORS step, as the sign-in code's route.
const RunnerLoginPath = "/api/v0/runner/login"

// runnerLogin answers RunnerLoginPath. Only a program asks to join
// (agentbus join, agentbus login), and a program sends no Origin and no
// Sec-Fetch-Site: a request from any web page is refused, this service's own
// pages too, since a page's origin proves nothing about its host where
// control listens on an address other than loopback. A new sign-in is taken
// only as application/json.
func (a *API) runnerLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if fromPage(r) {
		writeError(w, http.StatusForbidden, "a machine asks to join only with agentbus join, not from a web page")
		return
	}
	if r.Method == http.MethodPost {
		ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
		if !strings.EqualFold(strings.TrimSpace(ct), "application/json") {
			writeError(w, http.StatusUnsupportedMediaType, "the body must be application/json")
			return
		}
	}
	if !a.self(w, r) {
		notAllowed(w, "GET, POST, DELETE")
	}
}

// fromPage reports whether a browser sent r: it carries Origin, or a
// Sec-Fetch-Site other than none (a request the person typed). A program
// sends neither.
func fromPage(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "none" {
		return true
	}
	return r.Header.Get("Origin") != ""
}

// sameOrigin reports whether r comes from a page on this service's own
// address, or from no page at all (a program on this machine sends no
// Origin). A browser sends Origin on every POST, and Sec-Fetch-Site too.
func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// Public reports whether ServeHTTP answers r without a token: the docs and
// every public row of the route table (the descriptions and the sign-in
// code's trade). The caller bounds how long such a
// request may take (cmd/agentbus, boundPublic), since anyone may send one.
func Public(r *http.Request) bool {
	p := r.URL.Path
	if isDocs(p) || p == SignInPath {
		return true
	}
	// By path, whatever the method: a public path answers every method
	// without a token, if only with 405.
	for i := range routes {
		if routes[i].public && routes[i].path == p {
			return true
		}
	}
	return false
}
