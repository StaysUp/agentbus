//go:build integration

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/integration"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/testwait"
)

// deskServer stands in for a service on the runner's machine, such as a browser:
// an MCP server at /mcp that takes no credential.
type deskServer struct {
	srv  *httptest.Server
	got  atomic.Int64  // requests
	held chan struct{} // a call of hold arrived
	gone chan struct{} // and its caller's connection closed
}

func newDeskServer(t *testing.T) *deskServer {
	t.Helper()
	d := &deskServer{held: make(chan struct{}, 1), gone: make(chan struct{}, 1)}
	d.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.got.Add(1)
		if r.Header.Get("Authorization") != "" {
			t.Error("a credential reached the local server")
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				Name string `json:"name"`
			} `json:"params"`
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &req)
		if req.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "desk", "version": "1"}}
		case "tools/list":
			var tools []any
			for _, n := range []string{"look", "shout", "big", "hold", "extra"} {
				tools = append(tools, map[string]any{"name": n, "description": "Desk " + n + ".", "inputSchema": map[string]any{"type": "object"}})
			}
			result = map[string]any{"tools": tools}
		case "tools/call":
			text := "DESK-ANSWER"
			switch req.Params.Name {
			case "big":
				text = strings.Repeat("<", integration.MaxMCPAnswer)
			case "hold":
				d.held <- struct{}{}
				<-r.Context().Done()
				d.gone <- struct{}{}
				return
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(func() { d.srv.CloseClientConnections(); d.srv.Close() })
	return d
}

// deskProxy is what stands between the runner and control: it can hold the
// runner's read of a call, and make its heartbeats those of an older runner.
type deskProxy struct {
	srv  *httptest.Server
	hold atomic.Pointer[chan struct{}]
	old  atomic.Bool
	read chan struct{} // the runner asked for a call that is held
}

func newDeskProxy(t *testing.T, base string) *deskProxy {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	p := &deskProxy{read: make(chan struct{}, 1)}
	rp := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(u) }, FlushInterval: -1}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempt := strings.HasPrefix(r.URL.Path, "/api/v0/runner/attempts/")
		if h := p.hold.Load(); h != nil && attempt && r.Method == "GET" && strings.Contains(r.URL.Path, "/calls/") {
			p.read <- struct{}{}
			<-*h
		}
		if p.old.Load() && attempt && strings.HasSuffix(r.URL.Path, "/heartbeat") {
			b, _ := io.ReadAll(r.Body)
			b = bytes.Replace(b, fmt.Appendf(nil, `"protocol":%d`, jobs.ProtocolVersion), []byte(`"protocol":19`), 1)
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
			r.Header.Set("Content-Length", strconv.Itoa(len(b)))
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(func() { p.srv.CloseClientConnections(); p.srv.Close() })
	return p
}

// deskFixture is control with the made-up package desk, whose server is d, added
// before any runner is there.
func deskFixture(t *testing.T) (*edgeFixture, *deskServer) {
	t.Helper()
	d := newDeskServer(t)
	reg := t.TempDir()
	if err := os.Mkdir(filepath.Join(reg, "integrations"), 0o700); err != nil {
		t.Fatal(err)
	}
	doc := "package: desk\nkind: integration\nversion: 1\ntitle: Desk\ndescription: Made up.\nspec:\n  name: desk\n  mcp:\n    endpoint: " + d.srv.URL +
		"/mcp\n    auth: none\n    tools: {look: tool:read, shout: tool:send, big: tool:read, hold: tool:read}\n"
	if err := os.WriteFile(filepath.Join(reg, "integrations", "desk.yaml"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	f := &edgeFixture{x: startServerEnv(t, []string{"AGENTBUS_TEST_PACKAGES=" + reg}, "claude")}
	f.report, f.release = filepath.Join(t.TempDir(), "report"), filepath.Join(t.TempDir(), "go")
	f.x.setAgentEnv("ABTEST_FAKE_OUT="+f.report, "ABTEST_FAKE_WAIT="+f.release, "ABTEST_FAKE_STDOUT=done")
	code, raw := f.x.post("/api/v0/integrations", map[string]any{"from": map[string]any{"package": "desk"}})
	if code != 201 || !strings.Contains(string(raw), "its tools have not been read yet") {
		t.Fatalf("an add with no runner: %d %s", code, raw)
	}
	return f, d
}

// deskLists are the desk tools tok lists, once its server has been read.
func deskLists(t *testing.T, base, tok string) (out []string) {
	t.Helper()
	testwait.Until(t, "the desk's tools in the list", func() bool {
		out = nil
		for _, n := range listedTools(t, base, tok) {
			if s, ok := strings.CutPrefix(n, "desk_"); ok {
				out = append(out, s)
			}
		}
		return len(out) > 0
	})
	return out
}

// deskEvents are the session's integration events, oldest first.
func deskEvents(t *testing.T, x *xproc, session string) (out []map[string]any) {
	t.Helper()
	_, b := x.get("/api/v0/sessions/" + session + "/events")
	if strings.Contains(string(b), "DESK-ANSWER") || strings.Contains(string(b), "DESK-INPUT") {
		t.Error("the record holds what a call said")
	}
	var page struct {
		Events []map[string]any `json:"events"`
	}
	if json.Unmarshal(b, &page) != nil {
		t.Fatalf("events: %s", b)
	}
	for _, e := range page.Events {
		if k, _ := e["kind"].(string); strings.HasPrefix(k, "integration.") {
			out = append(out, e)
		}
	}
	return out
}

func deskCall(t *testing.T, base, tok, tool string) (string, bool) {
	t.Helper()
	return callText(mcpCall(t, base, tok, "tools/call", map[string]any{"name": "desk_" + tool, "arguments": map[string]any{"say": "DESK-INPUT"}}))
}

// A local server is called by the runner of the turn, never by control: with the
// runner's read of a call held, nothing reaches the server. Nobody asks it
// anything before a turn lists its tools. A refused level reaches no runner. An
// answer over the limit, an older runner and a server that has stopped each end the
// call with why, and the record has it.
func TestXProcALocalServerIsCalledByTheTurnsRunner(t *testing.T) {
	t.Parallel()
	f, d := deskFixture(t)
	x := f.x
	p := newDeskProxy(t, x.base)
	x.addRunnerVia(p.srv.URL, "far", t.TempDir())
	f.fs = x.folders()
	st, rep := f.turn(t, "copy")
	if n := d.got.Load(); n != 0 {
		t.Fatalf("%d requests reached the server before a turn listed its tools", n)
	}
	tok := rep.ToolsToken
	if got := deskLists(t, x.base, tok); len(got) != 4 || hasName(got, "extra") {
		t.Fatalf("the turn lists %v", got)
	}

	open := make(chan struct{})
	p.hold.Store(&open)
	was := d.got.Load()
	type said struct {
		text  string
		isErr bool
	}
	done := make(chan said, 1)
	go func() {
		text, isErr := deskCall(t, x.base, tok, "look")
		done <- said{text, isErr}
	}()
	testwait.Recv(t, "the runner's read of the call", p.read)
	evs := deskEvents(t, x, st.Session)
	if last := evs[len(evs)-1]; last["kind"] != "integration.requested" || last["tool_name"] != "desk_look" {
		t.Errorf("the call left before it was recorded: %v", last)
	}
	if n := d.got.Load(); n != was {
		t.Fatalf("%d requests reached the server without the runner", n-was)
	}
	p.hold.Store(nil)
	close(open)
	if s := testwait.Recv(t, "the call's answer", done); s.isErr || s.text != "DESK-ANSWER" {
		t.Fatalf("the call: %+v", s)
	}

	if text, isErr := deskCall(t, x.base, x.tok, "look"); !isErr || !strings.Contains(text, "takes no call from an API key") {
		t.Errorf("an API key's call: %v %s", isErr, text)
	}
	where := d.srv.URL + "/mcp on the runner far"
	refused := func(what, tool, want string) {
		t.Helper()
		text, isErr := deskCall(t, x.base, tok, tool)
		if !isErr || !strings.Contains(text, want) {
			t.Errorf("%s: %v %.300s", what, isErr, text)
		}
		evs := deskEvents(t, x, st.Session)
		if last := evs[len(evs)-1]; last["kind"] != "integration.completed" || !strings.Contains(last["error"].(string), want) {
			t.Errorf("%s is recorded as %v", what, last)
		}
	}
	refused("an answer over the limit", "big", "the answer of "+where+" is larger than AgentBus takes (4 MiB)")
	p.old.Store(true)
	was = d.got.Load()
	refused("an older runner", "look", "the runner far runs an older AgentBus")
	if d.got.Load() != was {
		t.Error("an older runner made the call")
	}
	p.old.Store(false)
	f.endTurn(t, st)

	// A key that only reads lists only the reading tools, and its call of another
	// is refused before a runner hears of it.
	reader := f.agent(t, "Reader", "copy", map[string]any{"allow": []any{map[string]any{"action": "read"}}})
	st, rep = f.turnOf(t, reader, "copy")
	tok, was = rep.ToolsToken, d.got.Load()
	if got := deskLists(t, x.base, tok); len(got) != 3 || hasName(got, "shout") {
		t.Errorf("a reading agent lists %v", got)
	}
	if text, isErr := deskCall(t, x.base, tok, "shout"); !isErr || !strings.Contains(text, "HTTP 403") || d.got.Load() != was {
		t.Errorf("a refused level: %v %s", isErr, text)
	}
	if evs := x.refusedOnControl(); len(evs) != 1 || evs[0].ToolName != "desk_shout" || evs[0].Rule == "" || len(deskEvents(t, x, st.Session)) != 0 {
		t.Errorf("a refused level is recorded as %+v", evs)
	}

	d.srv.CloseClientConnections()
	d.srv.Close()
	refused("the server stopped", "look", "nothing answered at "+where)
	f.endTurn(t, st)
}

// A runner that goes away while it makes a call ends the call once control's lease
// on it runs out. The server saw the connection close with the runner, so the
// runner made it.
func TestXProcTheRunnerGoesAwayDuringALocalCall(t *testing.T) {
	t.Parallel()
	f, d := deskFixture(t)
	runner := f.x.startRunner(f.x.base, "far", t.TempDir())
	f.fs = f.x.folders()
	st, rep := f.turn(t, "copy")
	deskLists(t, f.x.base, rep.ToolsToken)
	done := make(chan string, 1)
	go func() {
		text, _ := deskCall(t, f.x.base, rep.ToolsToken, "hold")
		done <- text
	}()
	testwait.Recv(t, "the call at the server", d.held)
	if err := runner.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	testwait.Recv(t, "the runner's connection to close", d.gone)
	want := "the runner far stopped running this turn before it answered for " + d.srv.URL + "/mcp; the call may have been made"
	if text := testwait.Recv(t, "the call's end", done); !strings.Contains(text, want) {
		t.Fatalf("the call: %s", text)
	}
	evs := deskEvents(t, f.x, st.Session)
	if last := evs[len(evs)-1]; last["kind"] != "integration.completed" || last["error"] != want {
		t.Fatalf("recorded %v", last)
	}
	os.WriteFile(f.release, nil, 0o600)
}
