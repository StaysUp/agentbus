//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// An agent with a line on the root's tree reads, through its tools, a turn that another
// agent opened by itself, with control and the runner two processes. Before the line it does
// not. The line goes while its turn runs: that turn keeps it, and the next one has none.
// By then the result of the hidden turn has been delivered into the opener's session, which
// the reader sees: that row is told, and names nothing of the work it came from.
func TestXProcAnAgentReadsATreeItsKeyNames(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	out := func(n string) string { return filepath.Join(dir, n) }
	list := func(name string) map[string]any {
		return map[string]any{"post": `/api/v0/mcp {"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_api","arguments":{"path":"/api/v0/turns?limit=1000"}}}`, "out": out(name)}
	}
	steps, _ := json.Marshal(map[string]any{
		"open":   []any{map[string]any{"post": `/api/v0/turns {"agent":"Helper","scratch":"own","prompt":"help"}`, "out": out("opened")}},
		"before": []any{list("before")},
		"with":   []any{list("with"), map[string]any{"wait": out("gate")}, list("still")},
		"after":  []any{list("after")},
	})
	x := startServerEnv(t, nil, "claude")
	x.setAgentEnv("ABTEST_FAKE_STEPS="+string(steps), `ABTEST_FAKE_STDOUT={"type":"result","session_id":"tree","result":"done"}`)
	x.addRunner("far", t.TempDir())
	f := x.folders()[0]
	opener, scout := saveAgentOf(t, x, "Opener", "direct"), saveAgentOf(t, x, "Watcher", "direct")
	saveAgentOf(t, x, "Helper", "direct")
	session := func() string { s, _ := sessionIn(t, x, f); return s }

	startAs(t, x, x.tok, session(), opener, "open")
	status, body := readOut(t, out("opened"))
	var opened turnStart
	if status[0] != '2' || json.Unmarshal(body, &opened) != nil || opened.Turn == "" {
		t.Fatalf("the agent opens a turn by itself: %s %s", status, body)
	}
	type row struct {
		ID     string
		Origin struct{ Kind, Session, Turn, Agent string }
	}
	// rows are the turns the agent was told of, as the tool answered it.
	rows := func(name string) (list []row) {
		t.Helper()
		status, body := readOut(t, out(name))
		var reply struct {
			Result struct{ Content []struct{ Text string } }
		}
		if status != "200" || json.Unmarshal(body, &reply) != nil || len(reply.Result.Content) == 0 {
			t.Fatalf("%s: %s %s", name, status, body)
		}
		var page struct{ Turns []row }
		text := reply.Result.Content[0].Text
		if err := json.NewDecoder(strings.NewReader(text[max(0, strings.Index(text, "{")):])).Decode(&page); err != nil || len(page.Turns) == 0 {
			t.Fatalf("%s: no list of turns: %v %s", name, err, text)
		}
		return page.Turns
	}
	tells := func(name string) bool {
		t.Helper()
		return slices.ContainsFunc(rows(name), func(r row) bool { return r.ID == opened.Turn })
	}
	var me struct{ ID string }
	if code, raw := x.get("/api/v0/keys/me"); code != 200 || json.Unmarshal(raw, &me) != nil {
		t.Fatalf("the first key: %d", code)
	}
	key, version := agentKeyOf(t, x, scout), 1
	lines := func(policy map[string]any) {
		t.Helper()
		if code, raw := x.do("PATCH", "/api/v0/keys/"+key, map[string]any{"version": version, "policy": policy}); code != 200 {
			t.Fatalf("the lines: %d %s", code, raw)
		}
		version++
	}
	at := session()
	ends := func(st turnStart) {
		t.Helper()
		waitFor(t, "the turn ended", func() bool { return x.turnState(st.Turn) == queue.TurnCompleted })
	}
	ends(startAs(t, x, x.tok, at, scout, "before"))
	if tells("before") {
		t.Error("it reads the turn with no line")
	}
	lines(map[string]any{"allow": []any{map[string]any{"action": "read", "on": "Tree::" + me.ID}, map[string]any{"action": "mcp"}}})
	with := startAs(t, x, x.tok, at, scout, "with")
	if !tells("with") {
		t.Error("it does not read the turn with the line")
	}
	lines(map[string]any{})
	if err := os.WriteFile(out("gate"), []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !tells("still") {
		t.Error("the running turn lost the line it started with")
	}
	ends(with)
	// The result's turn, as the root reads it.
	var result row
	waitFor(t, "the result was delivered", func() bool {
		var page struct{ Turns []row }
		if code, raw := x.get("/api/v0/turns?limit=1000"); code != 200 || json.Unmarshal(raw, &page) != nil {
			t.Fatalf("the turns: %d %s", code, raw)
		}
		i := slices.IndexFunc(page.Turns, func(r row) bool { return r.Origin.Kind == "result" && r.Origin.Turn == opened.Turn })
		if i >= 0 {
			result = page.Turns[i]
		}
		return i >= 0
	})
	ends(startAs(t, x, x.tok, at, scout, "after"))
	if tells("after") {
		t.Error("the next turn reads on with no line")
	}
	told := slices.IndexFunc(rows("after"), func(r row) bool { return r.ID == result.ID })
	if told < 0 {
		t.Fatal("the result's turn is in a session the agent reads, and is not told")
	}
	if o := rows("after")[told].Origin; o.Kind != "result" || o.Session != "" || o.Turn != "" {
		t.Errorf("the row of the result names the hidden work: %+v", o)
	}
}
