package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// reachStore is a record and a queue with seedReach's workspaces.
//
// seedReach is a record with two machines: a Copy workspace ws_a with the
// asker's session s_asker, a session it opened (s_mine) and a sibling's
// (s_sib); ws_made, which s_asker made; ws_other, the person's other copy; a
// Direct workspace ws_d (s_d) and a copy ws_e (s_e), on machine reachM1 with
// ws_a; and ws_f (s_f) on reachM2.
func reachStore(t *testing.T) (*store.Store, *queue.Queue) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	q, err := queue.Open(filepath.Join(dir, "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	seedReach(t, st)
	return st, q
}

// The two machines of seedReach.
const (
	reachM1 = "con_00000000000000a1"
	reachM2 = "con_00000000000000a2"
)

// seedReach records reachStore's workspaces and sessions in st.
func seedReach(t *testing.T, st *store.Store) {
	t.Helper()
	ws := func(id, machine string, sandbox bool, maker string) {
		sb := sandbox
		e := event.Event{ID: "wc_" + id, Kind: event.WorkspaceCreated, Time: time.Now().UTC(), Workspace: id,
			Folder: "/f/" + id, FolderRef: "fld_" + id, Machine: machine, Sandbox: &sb}
		if maker != "" {
			e.Origin = &event.Origin{Kind: event.OriginAsked, Session: maker, Turn: "t_" + maker}
		}
		if _, err := st.AppendOnce(e); err != nil {
			t.Fatal(err)
		}
	}
	sess := func(session, workspace, asker string) {
		e := event.Event{ID: "sc_" + session, Kind: event.SessionCreated, Session: session, Workspace: workspace, Time: time.Now().UTC()}
		if asker != "" {
			e.Origin = &event.Origin{Kind: event.OriginAsked, Session: asker, Turn: "t_" + asker}
		}
		if _, err := st.AppendOnce(e); err != nil {
			t.Fatal(err)
		}
	}
	ws("ws_a", reachM1, true, "")
	sess("s_asker", "ws_a", "")
	sess("s_mine", "ws_a", "s_asker")
	sess("s_sib", "ws_a", "s_elsewhere")
	ws("ws_made", reachM1, true, "s_asker")
	sess("s_made", "ws_made", "s_asker")
	ws("ws_other", reachM1, true, "")
	sess("s_other", "ws_other", "")
	ws("ws_d", reachM1, false, "")
	sess("s_d", "ws_d", "")
	ws("ws_dmade", reachM1, true, "s_d") // a copy the Direct session made
	ws("ws_e", reachM1, true, "")
	sess("s_e", "ws_e", "")
	ws("ws_f", reachM2, true, "")
	sess("s_f", "ws_f", "")
	// Below the asker, and beside it: for the tree rule (inBranch).
	sess("s_grand", "ws_a", "s_mine")    // opened by a session the asker opened
	sess("s_sibkid", "ws_a", "s_sib")    // a sibling's child
	sess("s_widekid", "ws_d", "s_asker") // opened by the asker, in a Direct workspace
	// A branch 80 sessions deep under the asker: the walk has no depth
	// bound, since the depth cap retired in 0.6.11.
	prev := "s_asker"
	for i := 0; i < 80; i++ {
		next := fmt.Sprintf("s_deep%d", i)
		sess(next, "ws_a", prev)
		prev = next
	}
}

// The tree rule (his call, 2026-12-10): a turn token sends work only to its
// own session, a session its session opened, or one below those, and only
// to one whose policy is within its own (policy.Policy.Within). A sibling's
// session or child, the person's other sessions and another root's are
// outside it, for a Direct turn too. With no session it is refused.
func TestAskChecksSessionInBranch(t *testing.T) {
	t.Parallel()
	st, q := reachStore(t)
	a := &API{cfg: Config{Queue: q, Store: st}}
	check := func(g run.Grant, session string) int {
		w := httptest.NewRecorder()
		if _, ok := a.askChecks(w, g, &TurnRequest{Session: session, Agent: "claude", Prompt: "go"}); ok {
			return 0
		}
		return w.Code
	}
	copyAgent := run.ForTurn(run.Grant{Session: "s_asker", Root: "s_asker", Turn: "t1", Policy: policy.Of(policy.Copy)})
	direct := run.ForTurn(run.Grant{Session: "s_d", Root: "s_d", Turn: "t2", Policy: policy.Of(policy.Direct)})
	for _, c := range []struct {
		name    string
		g       run.Grant
		session string
		want    int
	}{
		{"copy: a session it opened", copyAgent, "s_mine", 0},
		{"copy: its own session", copyAgent, "s_asker", 0},
		{"copy: below a session it opened", copyAgent, "s_grand", 0},
		{"copy: a session in a workspace it made", copyAgent, "s_made", 0},
		{"copy: 80 sessions below it", copyAgent, "s_deep79", 0},
		{"copy: a sibling's session in its workspace", copyAgent, "s_sib", http.StatusForbidden},
		{"copy: a sibling's child", copyAgent, "s_sibkid", http.StatusForbidden},
		{"copy: one it opened, wider than its policy", copyAgent, "s_widekid", http.StatusForbidden},
		{"copy: the person's other copy", copyAgent, "s_other", http.StatusForbidden},
		{"copy: another root", copyAgent, "s_f", http.StatusForbidden},
		{"copy: no session", copyAgent, "", http.StatusForbidden},
		{"direct: its own session", direct, "s_d", 0},
		{"direct: another root's session", direct, "s_e", http.StatusForbidden},
		{"direct: a session it may read, not in its branch", direct, "s_asker", http.StatusForbidden},
	} {
		if got := check(c.g, c.session); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// GET /api/v0/sessions/{id}/search refuses a bad query, and pages.
func TestSearchRoute(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	now := time.Now().UTC()
	for i, text := range []string{"one needle", "two needle", "three needle"} {
		if _, _, err := e.store.Append(event.Event{ID: "e" + string(rune('0'+i)), Kind: event.TurnStarted, Time: now,
			Session: "s1", Turn: "t_" + string(rune('a'+i)), Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	get := func(q string) (int, store.SearchResult, string) {
		resp, out := do(t, e.req(t, "GET", "/api/v0/sessions/s1/search"+q, nil))
		var res store.SearchResult
		_ = json.Unmarshal([]byte(out), &res)
		return resp.StatusCode, res, out
	}
	for _, q := range []string{"", "?q=", "?q=a%00b", "?q=%ff", "?q=" + strings.Repeat("a", 257), "?q=a&q=b",
		"?q=a&limit=0", "?q=a&limit=201", "?q=a&before=x", "?q=a&before=1"} {
		if code, _, out := get(q); code != 400 {
			t.Errorf("%q: %d %s, want 400", q, code, out)
		}
	}
	code, res, out := get("?q=NEEDLE&limit=2")
	if code != 200 || len(res.Hits) != 2 || res.Hits[0].Snippet != "three needle" || res.NextBefore == nil {
		t.Fatalf("page 1: %d %s", code, out)
	}
	code, res, out = get("?q=NEEDLE&limit=2&before=" + url.QueryEscape(*res.NextBefore))
	if code != 200 || len(res.Hits) != 1 || res.Hits[0].Snippet != "one needle" || res.NextBefore != nil {
		t.Fatalf("page 2: %d %s", code, out)
	}
	if code, res, _ := get("?q=haystack"); code != 200 || len(res.Hits) != 0 || res.NextBefore != nil {
		t.Errorf("no match: %d %+v", code, res)
	}
}

// TestSearchUnknownAndWorkspaceID: GET /api/v0/sessions/{id}/search answers
// 404 no such session for an unknown id or a workspace id, and stays 200 for
// a known session with no turns yet.
func TestSearchUnknownAndWorkspaceID(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	now := time.Now().UTC()
	yes := true
	const wsID = "ws_1234567890abcdef"
	if _, _, err := e.store.Append(event.Event{ID: "wc-1", Kind: event.WorkspaceCreated,
		Time: now, Workspace: wsID, Sandbox: &yes}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.store.Append(event.Event{ID: "sc-1", Kind: event.SessionCreated,
		Time: now, Session: "s_empty", Workspace: wsID}); err != nil {
		t.Fatal(err)
	}
	doc := loadSpec(t)
	for _, id := range []string{"nobody", wsID} {
		out := check(t, doc, e, "GET", "/api/v0/sessions/"+id+"/search?q=needle", "", true, 404)
		if !strings.Contains(string(out), "no such session") {
			t.Errorf("%s: body = %s, want no such session", id, out)
		}
	}
	check(t, doc, e, "GET", "/api/v0/sessions/nobody/search", "", true, 400)
	check(t, doc, e, "GET", "/api/v0/sessions/s_empty/search?q=needle", "", true, 200)
}

// inTurnOf stores the turn's turn.started and a model.requested of the call in
// it, as a run and the gateway do: GET /api/v0/turns/{id}/calls/{call}
// answers only a turn's own calls, in the turn's own session.
func inTurnOf(t *testing.T, e *env, session, turn, exchange string) {
	t.Helper()
	if _, err := e.store.AppendOnce(event.Event{ID: "ts-" + session + "-" + turn, Kind: event.TurnStarted, Time: time.Now().UTC(),
		Session: session, Turn: turn}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.store.Append(event.Event{ID: "req-" + exchange, Kind: event.ModelRequested, Time: time.Now().UTC(),
		Session: session, Turn: turn, Exchange: exchange}); err != nil {
		t.Fatal(err)
	}
}

// GET /api/v0/turns/{id}/calls/{call}/pieces/{n} answers the stored bytes,
// unchanged, for a call of that turn only.
func TestCallPieceRoute(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	inTurnOf(t, e, "s1", "t_1", "x-1")
	inTurnOf(t, e, "s1", "t_2", "x-2")
	msg := `{"role":"user", "content":"<a> & é"}`
	if err := e.store.KeepCall(body.Call{Exchange: "x-1", Session: "s1", Vendor: "anthropic", Time: time.Now(),
		Request: body.Request{Top: json.RawMessage(`{}`), Pieces: []body.Piece{
			{Kind: body.System, Label: "text", JSON: json.RawMessage(`"Be brief."`)},
			{Kind: body.Message, Label: "user", JSON: json.RawMessage(msg)}}}}); err != nil {
		t.Fatal(err)
	}
	resp, out := do(t, e.req(t, "GET", "/api/v0/turns/t_1/calls/x-1/pieces/1", nil))
	sum := sha256.Sum256([]byte(msg))
	h := resp.Header
	if resp.StatusCode != 200 || out != msg || h.Get("Content-Type") != "application/json" ||
		h.Get("X-Piece-Hash") != hex.EncodeToString(sum[:]) || h.Get("X-Piece-Kind") != "message" ||
		h.Get("X-Piece-Label") != "user" || h.Get("X-Piece-Count") != "2" {
		t.Fatalf("piece 1: %d %q %v", resp.StatusCode, out, h)
	}
	if resp, out := do(t, e.req(t, "GET", "/api/v0/turns/t_1/calls/x-1/pieces/0", nil)); resp.StatusCode != 200 || out != `"Be brief."` {
		t.Errorf("piece 0: %d %q", resp.StatusCode, out)
	}
	for _, p := range []string{"/api/v0/turns/t_1/calls/x-1/pieces/2", "/api/v0/turns/t_1/calls/x-1/pieces/reply",
		"/api/v0/turns/t_1/calls/x-2/pieces/0", "/api/v0/turns/t_2/calls/x-1/pieces/0", "/api/v0/turns/t_1/calls/x-3/pieces/0",
		"/api/v0/turns/t_1/calls/x-1/pieces/01", "/api/v0/turns/t_1/calls/x-1/pieces/-1"} {
		if resp, out := do(t, e.req(t, "GET", p, nil)); resp.StatusCode != 404 {
			t.Errorf("%s: %d %s, want 404", p, resp.StatusCode, out)
		}
	}
	reply := `{"role":"assistant","content":[{"type":"text","text":"ok"}]}`
	if err := e.store.KeepReply(body.Reply{Exchange: "x-1", Status: 200, Stop: "end_turn", Time: time.Now(), Message: json.RawMessage(reply)}); err != nil {
		t.Fatal(err)
	}
	if resp, out := do(t, e.req(t, "GET", "/api/v0/turns/t_1/calls/x-1/pieces/reply", nil)); resp.StatusCode != 200 || out != reply ||
		resp.Header.Get("X-Piece-Label") != "assistant" {
		t.Errorf("reply: %d %q", resp.StatusCode, out)
	}
}

// With an origin configured, a piece's headers are exposed to that origin's
// browser cockpit; without one, nothing is exposed.
func TestCallPieceExposesHeadersToOrigin(t *testing.T) {
	t.Parallel()
	e := newEnv(t) // configured with origin
	inTurnOf(t, e, "s1", "t_1", "x-1")
	if err := e.store.KeepCall(body.Call{Exchange: "x-1", Session: "s1", Vendor: "anthropic", Time: time.Now(),
		Request: body.Request{Top: json.RawMessage(`{}`), Pieces: []body.Piece{{Kind: body.Message, Label: "user", JSON: json.RawMessage(`{"role":"user","content":"hi"}`)}}}}); err != nil {
		t.Fatal(err)
	}
	r := e.req(t, "GET", "/api/v0/turns/t_1/calls/x-1/pieces/0", nil)
	r.Header.Set("Origin", origin)
	resp, _ := do(t, r)
	exp := resp.Header.Get("Access-Control-Expose-Headers")
	if resp.StatusCode != 200 || resp.Header.Get("Access-Control-Allow-Origin") != origin {
		t.Fatalf("%d, allow-origin %q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}
	for _, h := range []string{"X-Piece-Kind", "X-Piece-Hash", "X-Piece-Count", "X-Piece-Label"} {
		if !strings.Contains(exp, h) {
			t.Errorf("Access-Control-Expose-Headers %q lacks %s", exp, h)
		}
	}
	r = e.req(t, "GET", "/api/v0/turns/t_1/calls/x-1/pieces/0", nil)
	r.Header.Set("Origin", "http://evil.example")
	if resp, _ := do(t, r); resp.Header.Get("Access-Control-Expose-Headers") != "" {
		t.Error("headers exposed to an origin that is not allowed")
	}
}

// Without -origin, every origin gets the piece's headers exposed.
func TestCallPieceExposesHeadersToAnyOrigin(t *testing.T) {
	t.Parallel()
	e := newEnvOrigin(t, filepath.Join(t.TempDir(), "events.db"), "")
	inTurnOf(t, e, "s1", "t_1", "x-1")
	if err := e.store.KeepCall(body.Call{Exchange: "x-1", Session: "s1", Vendor: "anthropic", Time: time.Now(),
		Request: body.Request{Top: json.RawMessage(`{}`), Pieces: []body.Piece{{Kind: body.Message, Label: "user", JSON: json.RawMessage(`{"role":"user","content":"hi"}`)}}}}); err != nil {
		t.Fatal(err)
	}
	r := e.req(t, "GET", "/api/v0/turns/t_1/calls/x-1/pieces/0", nil)
	r.Header.Set("Origin", "http://example.test")
	resp, _ := do(t, r)
	if resp.StatusCode != 200 || resp.Header.Get("Access-Control-Allow-Origin") != "*" ||
		!strings.Contains(resp.Header.Get("Access-Control-Expose-Headers"), "X-Piece-Hash") {
		t.Fatalf("%d %v", resp.StatusCode, resp.Header)
	}
}

// ptr is a pointer to v.
func ptr[T any](v T) *T { return &v }
