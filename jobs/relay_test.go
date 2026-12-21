package jobs

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/adapter/chatcompletions"
	"github.com/staysup/agentbus/applied"
	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// calls is a record that knows some calls: their session and turn.
type calls map[string][2]string

func (c calls) OpenHoldsOfTurn(string) ([]store.OpenHold, error)        { return nil, nil }
func (c calls) Made(string) (bool, error)                               { return false, nil }
func (c calls) AppendOnce(event.Event) (bool, error)                    { return true, nil }
func (c calls) ApprovalEvents() ([]event.Event, error)                  { return nil, nil }
func (c calls) Applied(ids.WorkspaceID) (applied.State, error)          { return applied.Empty(), nil }
func (c calls) CostOfTurns([]string) (float64, error)                   { return 0, nil }
func (c calls) WorkspaceUsedAfter(ids.WorkspaceID, int64) (bool, error) { return false, nil }
func (c calls) KeepReply(body.Reply) error                              { return nil }
func (c calls) Continuation(string) (store.Continuation, error)         { return store.Continuation{}, nil }
func (c calls) CallSession(x string) (string, bool, error)              { v, ok := c[x]; return v[0], ok, nil }
func (c calls) Workspace(ids.WorkspaceID) (store.Workspace, bool, error) {
	return store.Workspace{}, false, nil
}
func (c calls) TurnText(string, string) (string, string, bool, error) {
	return "", "", false, nil
}
func (c calls) EventByID(string, string, string) (event.Event, bool, error) {
	return event.Event{}, false, nil
}
func (c calls) TurnClosed(string, string) (bool, error) { return false, nil }
func (c calls) OtherTurns(x, session, turn string) (bool, error) {
	v, ok := c[x]
	return ok && v[0] == session && v[1] != turn, nil
}

// The relay records a call under the runner's exchange name only when that
// name cannot reach another call: the shape of a gateway's id, none of
// control's own gateways' names, no call of another session or of another
// turn of this one.
func TestExchangeOfRunner(t *testing.T) {
	u, _ := url.Parse("http://127.0.0.1:1")
	mem := &event.Memory{}
	g := gateway.New(u, anthropic.Adapter{}, mem)
	defer g.Close()
	rec := calls{"x-0000000a-1": {"other", "t_9"}, "x-0000000a-2": {"s1", "t_0"}, "x-0000000a-3": {"s1", "t_1"}}
	s := &Server{cfg: Config{Relay: map[string]Upstream{"anthropic": {URL: u, Gateways: []*gateway.Gateway{g}}}, Record: rec}}
	// A name control's own gateway gave: its call's events say it.
	req := httptest.NewRequest("POST", "/relay/anthropic/v1/messages", strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
	g.ServeRelayed(httptest.NewRecorder(), req, gateway.Relayed{Session: "s0", Turn: "t_0", Path: "/v1/messages",
		Refuse: &gateway.Refusal{Status: 403, Body: []byte(`{}`)}})
	g.Settle("s0", "t_0", time.Second)
	own := mem.Events()[0].Exchange
	if !exchangeID.MatchString(own) {
		t.Fatalf("control's own name %q", own)
	}
	for x, want := range map[string]string{
		"x-0123abcd-7":  "x-0123abcd-7", // new
		"x-0000000a-3":  "x-0000000a-3", // this turn's own call
		"x-0000000a-1":  "",             // another session's
		"x-0000000a-2":  "",             // another turn's
		"anything else": "",
		own:             "",
	} {
		r, _ := http.NewRequest("POST", "/", nil)
		r.Header.Set(gateway.ExchangeHeader, x)
		if got := s.exchangeOf(r, "s1", "t_1"); got != want {
			t.Errorf("%q: %q, want %q", x, got, want)
		}
	}
}

// A vendor's API key goes to its own harness's calls only, and in the header
// that vendor reads: the agent's placeholder, in whichever header, goes.
func TestAPIKeyToItsOwnVendor(t *testing.T) {
	src := credentials.Plug{credentials.AccessAPI: fixedKey{"claude": {Token: "fake-anth", Header: "X-Api-Key"}, "codex": {Token: "fake-oai"}}}
	s := &Server{cfg: Config{Credentials: src}}
	claudeJob := queue.Job{Spec: queue.Spec{Harness: "claude", Access: "api"}}
	anth := Upstream{Access: credentials.AccessAPI, Harness: "claude"}
	oai := Upstream{Access: credentials.AccessAPI, Harness: "codex"}
	set, sub, refused := s.turnCredential(claudeJob, anth)
	if refused != nil {
		t.Fatalf("refused: %s", refused.Body)
	}
	// A key is no subscription: its reply's plan usage is stored nowhere.
	if sub != (gateway.Signin{}) {
		t.Fatalf("an API key named subscription %+v", sub)
	}
	h := http.Header{"Authorization": {"Bearer abr_placeholder"}, "X-Goog-Api-Key": {"abr_placeholder"}}
	set(h)
	if h.Get("X-Api-Key") != "fake-anth" || h.Get("Authorization") != "" || h.Get("X-Goog-Api-Key") != "" {
		t.Fatalf("headers: %v", h)
	}
	if _, _, refused := s.turnCredential(claudeJob, oai); refused == nil || refused.Status != http.StatusForbidden {
		t.Fatal("claude's key went to OpenAI's path")
	}
	// An API-key agent's call on a subscription's path gets nothing either.
	if _, _, refused := s.turnCredential(claudeJob, Upstream{Access: credentials.AccessSubscription, Harness: "claude"}); refused == nil {
		t.Fatal("an API-key agent got the subscription")
	}
	set, _, _ = s.turnCredential(queue.Job{Spec: queue.Spec{Harness: "codex", Access: "api"}}, oai)
	h = http.Header{"Authorization": {"Bearer abr_placeholder"}}
	set(h)
	if h.Get("Authorization") != "Bearer fake-oai" {
		t.Fatalf("codex headers: %v", h)
	}
}

// A keyless upstream's calls (a local model endpoint) read no credential:
// the header only takes the agent's stand-in off, no key takes its place,
// and no source is consulted (an empty Plug would refuse a read).
func TestKeylessUpstreamTakesNoCredential(t *testing.T) {
	s := &Server{cfg: Config{Credentials: credentials.Plug{}}}
	set, sub, refused := s.turnCredential(queue.Job{Spec: queue.Spec{Harness: "opencode", Access: "local"}},
		Upstream{Access: "local", Keyless: true})
	if refused != nil {
		t.Fatalf("refused: %s", refused.Body)
	}
	// No key is no subscription: its reply's plan usage is stored nowhere.
	if sub != (gateway.Signin{}) {
		t.Fatalf("a keyless call named subscription %+v", sub)
	}
	h := http.Header{"Authorization": {"Bearer abr_placeholder"}, "X-Api-Key": {"abr_placeholder"},
		"X-Goog-Api-Key": {"abr_placeholder"}, "Content-Type": {"application/json"}}
	set(h)
	if h.Get("Authorization") != "" || h.Get("X-Api-Key") != "" || h.Get("X-Goog-Api-Key") != "" {
		t.Fatalf("headers: %v", h)
	}
	if h.Get("Content-Type") != "application/json" {
		t.Fatalf("the strip took a header it is not for: %v", h)
	}
	// Another access (or an unresolved agent) on the keyless upstream is
	// refused before forwarding, matching keyed upstreams.
	_, _, refused = s.turnCredential(queue.Job{Spec: queue.Spec{Harness: "opencode", Access: credentials.AccessOpenRouter}},
		Upstream{Access: "local", Keyless: true})
	if refused == nil || refused.Status != http.StatusForbidden {
		t.Fatalf("expected 403 refusal for mismatched access, got %+v", refused)
	}
}

// fixedKey gives each harness its key.
type fixedKey map[string]credentials.Cred

func (f fixedKey) Credential(n credentials.Need) (credentials.Cred, error) {
	c, ok := f[n.Harness]
	if !ok {
		return credentials.Cred{}, &credentials.Missing{Why: "none"}
	}
	return c, nil
}

func (c calls) InTurn(string, string, string) (bool, error) { return false, nil }
func (c calls) KeepCall(body.Call) error                    { return nil }
func (c calls) PieceBytes(string) ([]byte, bool, error)     { return nil, false, nil }

func (c calls) ExchangeElsewhere(string, string, string) (bool, error) { return false, nil }
func (c calls) KeepPiece(string, []byte) (bool, error)                 { return false, nil }
func (c calls) ForgetSent([]string) error                              { return nil }
func (c calls) AppendOnceAll(evs []event.Event) ([]bool, error)        { return make([]bool, len(evs)), nil }

// Control restarted with no local endpoint set while a local turn still
// ran: the turn's next call is refused at the relay in the words a new turn
// gets (credentials.LocalNotSet). Its gateway was made with no address, so
// the call must not reach it. A call with no running turn's stand-in is
// refused as on any relay, and learns nothing of the endpoint.
func TestRelayRefusesALocalCallWithNoEndpoint(t *testing.T) {
	g := gateway.New(nil, chatcompletions.Adapter{}, &event.Memory{})
	t.Cleanup(g.Close)
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	relays := map[string]Upstream{"local": {Access: "local", Keyless: true, Gateways: []*gateway.Gateway{g}}}
	s, err := New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, Credentials: credentials.Plug{}, Relay: relays})
	if err != nil {
		t.Fatal(err)
	}
	rn, err := q.RegisterRunner(queue.DefaultTeam, "r", nil, queue.HashToken("tok"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "opencode", Access: "local", Folder: "/x", Prompt: "hi"}, queue.Links{}); err != nil {
		t.Fatal(err)
	}
	_, a, ok, _, err := q.Take(rn.ID, 30*time.Second, queue.LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("take: %v %v", ok, err)
	}
	if _, _, err := q.Start(rn.ID, a.ID, a.Number, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	relay := s.Relay()
	do := func(cred string) (int, string) {
		r := httptest.NewRequest("POST", "/relay/local/v1/chat/completions",
			strings.NewReader(`{"model":"llama3.1","messages":[{"role":"user","content":"hi"}]}`))
		r.Header.Set("Authorization", "Bearer "+cred)
		w := httptest.NewRecorder()
		relay.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	if code, body := do(s.standIn(rn.ID, a.ID, a.Number)); code != http.StatusServiceUnavailable || !strings.Contains(body, credentials.LocalNotSet) {
		t.Fatalf("the running turn's call: %d %s", code, body)
	}
	if code, body := do("abr_not-a-stand-in"); code != http.StatusUnauthorized || strings.Contains(body, credentials.LocalNotSet) {
		t.Fatalf("a call with no turn's stand-in: %d %s", code, body)
	}
}
