package api

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// partEnv is an API over a real queue, so the participants table is the
// service's own: the credential path (participants.go) against what
// agentbus up wires, with no runner behind it.
func partEnv(t *testing.T) (*env, *queue.Queue) {
	t.Helper()
	db, err := settings.OpenDB(filepath.Join(t.TempDir(), settings.DBFile), nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil, ids.OwnerID(st.Owner()))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	a, err := New(Config{Store: st, Keys: keysOf(token), Participants: q, Port: port,
		BaseURL: "http://127.0.0.1:" + port, Settings: db})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = a
	srv.Start()
	t.Cleanup(func() { srv.Close(); q.Close(); st.Close(); db.Close() })
	return &env{srv: srv, api: a, store: st, port: port}, q
}

// makePart makes a participant and returns its credential, the one string
// the table never keeps.
func makePart(t *testing.T, q *queue.Queue, name string) (string, queue.Participant) {
	t.Helper()
	cred, err := NewParticipantKey()
	if err != nil {
		t.Fatal(err)
	}
	p, err := q.CreateParticipant(queue.DefaultTeam, name, HashOf(cred), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return cred, p
}

// mcpCall is one JSON-RPC request of the transport door.
func mcpCall(t *testing.T, e *env, cred, method, params string) (int, string) {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":"` + method + `"`
	if params != "" {
		body += `,"params":` + params
	}
	body += `}`
	return callAs(t, e, cred, "POST", "/api/v0/mcp", body)
}

// The transport door admits a participant's credential (R2: the transport
// grants nothing itself), and its tools list holds only what its grant may
// call: the four mail routes, and nothing of the registry, while the
// person's key still sees all of it.
func TestParticipantTransportAdmission(t *testing.T) {
	e, q := partEnv(t)
	cred, _ := makePart(t, q, "carrie")

	code, raw := mcpCall(t, e, cred, "initialize", `{"protocolVersion":"2025-06-18"}`)
	if code != http.StatusOK || !strings.Contains(raw, `"serverInfo"`) {
		t.Fatalf("initialize: %d %s", code, raw)
	}
	code, raw = mcpCall(t, e, cred, "tools/list", "")
	if code != http.StatusOK {
		t.Fatalf("tools/list: %d %s", code, raw)
	}
	var res struct {
		Result struct {
			Tools []mcpTool `json:"tools"`
		} `json:"result"`
		Error *rpcError `json:"error"`
	}
	if json.Unmarshal([]byte(raw), &res) != nil || res.Error != nil {
		t.Fatalf("tools/list: %s", raw)
	}
	var names []string
	for _, tl := range res.Result.Tools {
		names = append(names, tl.Name)
	}
	want := []string{"list_participants", "send_mail", "read_mail", "set_mail_cursor"}
	if !slices.Equal(names, want) {
		t.Errorf("a participant's list holds %v; want exactly the mail tools %v", names, want)
	}

	// Not a bare server: the registry serves its tools, so the four above
	// are the filtering, and every registry tool is hidden from a
	// participant: the apps and the call tool are a turn's alone
	// (listedApp).
	if n := len(e.api.toolSnap.Load().list); n == 0 {
		t.Fatal("the tool registry serves nothing; the comparison proves nothing")
	}
}

// A participant holds the mail class alone: a person route answers its own
// refusal, decided by the operation's own route exactly as the transport's
// doc says.
func TestParticipantPersonRouteRefused(t *testing.T) {
	e, q := partEnv(t)
	cred, _ := makePart(t, q, "carrie")
	code, raw := with(t, e, cred, "GET", "/api/v0/keys", "")
	if code != http.StatusForbidden || !strings.Contains(raw, turnWriteRefused) {
		t.Errorf("keys as a participant: %d %s", code, raw)
	}
}

// An abx_ credential that is not live answers the one 401 wording, and
// never falls through to the keys or the runner tokens: an API with no
// participants table (a runner's own) answers no abx_ token at all.
func TestParticipantCredential401s(t *testing.T) {
	e, q := partEnv(t)
	cred, p := makePart(t, q, "carrie")

	if code, raw := mcpCall(t, e, cred, "ping", ""); code != http.StatusOK {
		t.Fatalf("ping: %d %s", code, raw)
	}
	// Revoked by the operator's own command, in another process: 401 now.
	if _, err := q.RevokeParticipant(queue.DefaultTeam, p.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	code, raw := mcpCall(t, e, cred, "ping", "")
	if code != http.StatusUnauthorized || !strings.Contains(raw, "a valid bearer token is required") {
		t.Errorf("revoked participant: %d %s", code, raw)
	}
	// Well-shaped but never made: the same wording.
	ghost := "abx_0000000000000000000000000000000000000000000000000000000000000000"
	code, raw = mcpCall(t, e, ghost, "ping", "")
	if code != http.StatusUnauthorized || !strings.Contains(raw, "a valid bearer token is required") {
		t.Errorf("unknown credential: %d %s", code, raw)
	}

	// The credential is the participants table's alone: one that sits in
	// the runner tokens as well is never handed to them (authorized's
	// abx_ branch returns before the keys and the runner tokens).
	fall := "abx_1111111111111111111111111111111111111111111111111111111111111111"
	e.api.cfg.RunnerTokens = fakeTurns(e.store, map[string]run.Grant{fall: {Session: "ses_x", Turn: "t_1"}})
	code, raw = mcpCall(t, e, fall, "ping", "")
	if code != http.StatusUnauthorized || !strings.Contains(raw, "a valid bearer token is required") {
		t.Errorf("credential also in the runner tokens: %d %s", code, raw)
	}

	// An API with no participants table (a runner's own) answers no abx_
	// token: the prefix dispatch does not fall through to what it holds.
	st2, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st2.Close() })
	srv2 := httptest.NewUnstartedServer(nil)
	_, port2, _ := net.SplitHostPort(srv2.Listener.Addr().String())
	a2, err := New(Config{Store: st2, Keys: keysOf(token), Port: port2,
		BaseURL: "http://127.0.0.1:" + port2, RunnerTokens: fakeTurns(st2, map[string]run.Grant{cred: {}})})
	if err != nil {
		t.Fatal(err)
	}
	srv2.Config.Handler = a2
	srv2.Start()
	t.Cleanup(func() { srv2.Close() })
	e2 := &env{srv: srv2, api: a2, store: st2, port: port2}
	code, raw = mcpCall(t, e2, cred, "ping", "")
	if code != http.StatusUnauthorized || !strings.Contains(raw, "a valid bearer token is required") {
		t.Errorf("abx_ on an API with no participants table: %d %s", code, raw)
	}
}

// A participant's admitted request is noted as a use, so the operator's
// list shows when a credential was last presented.
func TestParticipantUseNoted(t *testing.T) {
	e, q := partEnv(t)
	cred, p := makePart(t, q, "carrie")
	if code, raw := mcpCall(t, e, cred, "ping", ""); code != http.StatusOK {
		t.Fatalf("ping: %d %s", code, raw)
	}
	ps, err := q.Participants(queue.DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	for _, got := range ps {
		if got.ID == p.ID && got.LastUsed == nil {
			t.Error("an admitted request did not note the participant's use")
		}
	}
}

// The route table holds one transport route: checkActions refuses a second,
// so the one door stays the one door.
func TestCheckActionsOneTransport(t *testing.T) {
	if err := checkActions(); err != nil {
		t.Fatalf("the table as shipped: %v", err)
	}
	routes = append(routes, route{method: "GET", path: "/api/v0/_second_transport", action: run.ActMail, transport: true})
	defer func() { routes = routes[:len(routes)-1] }()
	err := checkActions()
	if err == nil || !strings.Contains(err.Error(), "a second transport route") {
		t.Errorf("a second transport route: %v", err)
	}
}
