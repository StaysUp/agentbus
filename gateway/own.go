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
	"net/http"
	"net/url"
)

// SetOwnLogin makes the gateway send each call of a turn on its tool's own
// login (Credential.Own) to vendor, the vendor's own address, in place of
// the upstream it was made with. Call it before serving. A gateway with
// none sends no call there: a call of such a turn must then carry a
// stand-in, which it has none of, and is refused (Credential.Turn).
func (g *Gateway) SetOwnLogin(vendor *url.URL) { g.own = vendor }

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
