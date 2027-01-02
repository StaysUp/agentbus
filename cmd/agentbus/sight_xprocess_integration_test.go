//go:build integration

package main

import (
	"bufio"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/packages/packagestest"
	"github.com/staysup/agentbus/policy"
)

// sightKey is a person's key, their agent, the turn it runs and that turn's own token.
type sightKey struct{ id, key, agent, name, session, turn, tools string }

func keyBelow(t *testing.T, x *xproc, bearer, name string) (id, key string) {
	t.Helper()
	code, raw := doAs(t, x, bearer, "POST", "/api/v0/keys", map[string]any{"name": name})
	var k struct{ ID, Key string }
	if code != 201 || json.Unmarshal(raw, &k) != nil || k.Key == "" {
		t.Fatalf("a key for %s: %d %s", name, code, raw)
	}
	return k.ID, k.Key
}

func agentAs(t *testing.T, x *xproc, bearer, name string) string {
	t.Helper()
	code, raw := doAs(t, x, bearer, "POST", "/api/v0/agents", packagestest.Fields(map[string]any{
		"name": name, "harness": "claude", "access": "subscription", "mode": "direct", "home": "person"}))
	var a struct{ ID string }
	if code != 201 || json.Unmarshal(raw, &a) != nil || a.ID == "" {
		t.Fatalf("agent %s: %d %s", name, code, raw)
	}
	return a.ID
}

// runningTurns makes agents and starts a turn of each, one at a time, as each writes the
// same report: of an agent it makes with p's key, and waits until it runs.
func runningTurns(t *testing.T, x *xproc, report string) func(p sightKey, agent, prompt string) sightKey {
	last := ""
	return func(p sightKey, agent, prompt string) sightKey {
		t.Helper()
		p.name, p.agent = agent, agentAs(t, x, p.key, agent)
		code, raw := doAs(t, x, p.key, "POST", "/api/v0/turns", map[string]any{"agent": agent, "prompt": prompt})
		var st turnStart
		if code != 202 || json.Unmarshal(raw, &st) != nil {
			t.Fatalf("a turn of %s: %d %s", agent, code, raw)
		}
		p.session, p.turn = st.Session, st.Turn
		waitFor(t, agent+" runs", func() bool {
			var rep fakeReport
			b, _ := os.ReadFile(report)
			if json.Unmarshal(b, &rep) != nil || rep.ToolsToken == "" || rep.ToolsToken == last {
				return false
			}
			p.tools = rep.ToolsToken
			return true
		})
		last = p.tools
		return p
	}
}

// The agents of one person work together with no line that says so, through the tools a
// running agent calls: one reviews the turn its person names, asks the other agent, and
// stops that turn. An agent of another person on the same control finds none of it.
func TestXProcTheAgentsOfOneKeySeeEachOther(t *testing.T) {
	t.Parallel()
	x := startServer(t, "claude")
	dir := t.TempDir()
	report, release := filepath.Join(dir, "report"), filepath.Join(dir, "go")
	x.setAgentEnv("ABTEST_FAKE_OUT="+report, "ABTEST_FAKE_WAIT="+release,
		`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"fake-resume-1"}`)
	x.addRunner("far")
	runs := runningTurns(t, x, report)
	key := func(name string) sightKey {
		id, k := keyBelow(t, x, x.tok, name)
		return sightKey{id: id, key: k}
	}
	ann, ben := key("ann"), key("ben")
	author, other := runs(ann, "Author", "write"), runs(ben, "Other", "hi")
	reviewer := runs(ann, "Reviewer", "review "+author.turn)
	for _, c := range []struct {
		who  sightKey
		sees bool
	}{{other, false}, {reviewer, true}} { // the last one stops the turn
		for path, want := range map[string]string{"/api/v0/agents": author.agent, "/api/v0/sessions?limit=100": author.session} {
			if refused, text := mcpTool(t, x, c.who.tools, "read_api", map[string]any{"path": path}); refused || strings.Contains(text, want) != c.sees {
				t.Errorf("%s, read_api %s: %s", c.who.name, path, text)
			}
		}
		for _, path := range []string{"/api/v0/turns/" + author.turn, "/api/v0/turns/" + author.turn + "/record", "/api/v0/sessions/" + author.session + "/events", "/api/v0/agents/" + author.agent} {
			if refused, text := mcpTool(t, x, c.who.tools, "read_api", map[string]any{"path": path}); refused == c.sees {
				t.Errorf("%s, read_api %s: %s", c.who.name, path, text)
			}
		}
		if refused, text := mcpTool(t, x, c.who.tools, "ask_agent", map[string]any{"agent": "Author", "prompt": "why"}); refused == c.sees {
			t.Errorf("%s asks Author: %s", c.who.name, text)
		}
		if refused, text := mcpTool(t, x, c.who.tools, "call_api", map[string]any{"method": "POST", "path": "/api/v0/turns/" + author.turn + "/stop"}); refused == c.sees {
			t.Errorf("%s stops Author's turn: %s", c.who.name, text)
		}
		if !c.sees && x.turnState(author.turn) != "working" {
			t.Errorf("Author's turn is %s after what %s did", x.turnState(author.turn), c.who.name)
		}
	}
	if t.Failed() {
		return // the turn was not stopped, so nothing below ends
	}
	x.waitTurnEnd(author.turn, "canceled")
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	x.waitTurnEnd(reviewer.turn, "completed")
	x.waitTurnEnd(other.turn, "completed")
}

// Two people on one control, with a runner that is a process of its own: neither lists,
// reads, sends to, stops, searches or streams what the other's key made, by name or by
// id, with their own key or through a running agent's tools. The key above both shares
// one agent, and both ask it, and each reads only the session they opened. The root
// sees all of it.
func TestXProcAKeySeesOnlyItsOwn(t *testing.T) {
	t.Parallel()
	x := startServer(t, "claude")
	dir := t.TempDir()
	report, release := filepath.Join(dir, "report"), filepath.Join(dir, "go")
	x.setAgentEnv("ABTEST_FAKE_OUT="+report, "ABTEST_FAKE_WAIT="+release,
		`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"fake-resume-1"}`)
	x.addRunner("far")

	teamID, team := keyBelow(t, x, x.tok, "team a")
	agentAs(t, x, team, "Shared")
	// person starts a turn that runs until release is there.
	runs := runningTurns(t, x, report)
	person := func(name, agent, prompt string) sightKey {
		id, key := keyBelow(t, x, team, name)
		return runs(sightKey{id: id, key: key}, agent, prompt)
	}
	alice := person("alice", "Painter", "quokka")
	// Before a line shares it, Alice may not ask the team's agent. A turn keeps the
	// lines it started with, so Bob's starts after.
	ask := map[string]any{"agent": "Shared", "prompt": "plan"}
	if code, raw := doAs(t, x, alice.key, "POST", "/api/v0/turns", ask); code != 400 || !strings.Contains(string(raw), "is not a saved agent") {
		t.Errorf("before it is shared: %d %s", code, raw)
	}
	lines := policy.Root()
	lines.Allow = append(lines.Allow, policy.Rule{Action: "read", On: "Agent::Shared"}, policy.Rule{Action: "startTurn", On: "Agent::Shared"})
	_, raw := doAs(t, x, x.tok, "GET", "/api/v0/keys/"+teamID, nil)
	var k struct{ Version int }
	if json.Unmarshal(raw, &k) != nil {
		t.Fatalf("the team's key: %s", raw)
	}
	if code, raw := doAs(t, x, x.tok, "PATCH", "/api/v0/keys/"+teamID, map[string]any{"version": k.Version, "policy": lines}); code != 200 {
		t.Fatalf("share: %d %s", code, raw)
	}
	bob := person("bob", "Mason", "axolotl")

	lists := []string{"/api/v0/agents", "/api/v0/sessions?limit=100", "/api/v0/turns?limit=100", "/api/v0/costs?by=session",
		"/api/v0/costs?by=agent", "/api/v0/costs?by=starting_key", "/api/v0/keys", "/api/v0/workspaces", "/api/v0/search?q=quokka", "/api/v0/search?q=axolotl"}
	of := func(p sightKey) []string {
		return []string{"/api/v0/agents/" + p.agent, "/api/v0/sessions/" + p.session, "/api/v0/sessions/" + p.session + "/events",
			"/api/v0/sessions/" + p.session + "/search?q=o", "/api/v0/turns?session=" + p.session, "/api/v0/turns/" + p.turn,
			"/api/v0/turns/" + p.turn + "/tools", "/api/v0/turns/" + p.turn + "/calls"}
	}
	for _, c := range []struct {
		who         string
		mine, other sightKey
	}{{"alice", alice, bob}, {"bob", bob, alice}} {
		words := []string{c.other.agent, c.other.name, c.other.session, c.other.turn, c.other.id, "team a"}
		clean := func(what, text string) {
			t.Helper()
			for _, w := range words {
				if strings.Contains(text, w) {
					t.Errorf("%s, %s: holds %q: %s", c.who, what, w, text)
				}
			}
		}
		acts := []struct {
			path string
			body map[string]any
		}{
			{"/api/v0/turns", map[string]any{"session": c.other.session, "prompt": "hello"}},
			{"/api/v0/turns", map[string]any{"agent": c.other.name, "prompt": "hello"}},
			{"/api/v0/turns", map[string]any{"agent": c.other.agent, "prompt": "hello"}},
			{"/api/v0/turns/" + c.other.turn + "/stop", nil},
		}
		for how, bearer := range map[string]string{"their key": c.mine.key, "their agent": c.mine.tools} {
			for _, path := range lists {
				code, raw := doAs(t, x, bearer, "GET", path, nil)
				if code == 200 {
					clean(how+" "+path, string(raw))
				} else if !strings.Contains(path, "/search") {
					t.Errorf("%s, %s, GET %s: %d %s", c.who, how, path, code, raw)
				}
			}
			// Nor the other's key, nor the team's above both.
			for _, path := range append(of(c.other), "/api/v0/keys/"+c.other.id, "/api/v0/keys/"+c.other.id+"/made", "/api/v0/keys/"+teamID) {
				if code, raw := doAs(t, x, bearer, "GET", path, nil); code != 404 {
					t.Errorf("%s, %s, GET %s: %d %s", c.who, how, path, code, raw)
				}
			}
			// An act is answered as one on a thing that is not there, to the letter.
			gone := strings.NewReplacer(c.other.session, "0123456789abcdef", c.other.agent, "a_0123456789abcdef", c.other.name, "Nobody", c.other.turn, "t_0123456789abcdef")
			for _, a := range acts {
				body, _ := json.Marshal(a.body)
				code, raw := doAs(t, x, bearer, "POST", a.path, json.RawMessage(body))
				want, none := doAs(t, x, bearer, "POST", gone.Replace(a.path), json.RawMessage(gone.Replace(string(body))))
				if code/100 != 4 || code != want || gone.Replace(string(raw)) != string(none) {
					t.Errorf("%s, %s, POST %s %s: %d %s, and of one that is not there: %d %s", c.who, how, a.path, body, code, raw, want, none)
				}
			}
		}
		// Through the tools an agent calls, as its tool client sends them.
		for _, path := range append(of(c.other), "/api/v0/agents", "/api/v0/sessions?limit=100", "/api/v0/turns?limit=100") {
			refused, text := mcpTool(t, x, c.mine.tools, "read_api", map[string]any{"path": path})
			if strings.Contains(path, "?limit") || path == "/api/v0/agents" {
				if refused {
					t.Errorf("%s's agent, read_api %s: %s", c.who, path, text)
				}
				clean("read_api "+path, text)
			} else if !refused {
				t.Errorf("%s's agent, read_api %s: %s", c.who, path, text)
			}
		}
		for _, args := range []map[string]any{{"agent": c.other.name, "prompt": "hello"}, {"agent": c.other.agent, "prompt": "hello"}} {
			if refused, text := mcpTool(t, x, c.mine.tools, "ask_agent", args); !refused {
				t.Errorf("%s's agent asks %v: %s", c.who, args, text)
			}
		}
		if refused, text := mcpTool(t, x, c.mine.tools, "call_api", map[string]any{"method": "POST", "path": "/api/v0/turns/" + c.other.turn + "/stop"}); !refused {
			t.Errorf("%s's agent stops the other's turn: %s", c.who, text)
		}
		// Their own is all there, for the key and for the agent.
		for _, path := range of(c.mine) {
			for how, bearer := range map[string]string{"their key": c.mine.key, "their agent": c.mine.tools, "the root": x.tok} {
				if code, raw := doAs(t, x, bearer, "GET", path, nil); code != 200 {
					t.Errorf("%s of %s's own, GET %s: %d %s", how, c.who, path, code, raw)
				}
			}
		}
		if s := x.turnState(c.other.turn); s != "working" {
			t.Errorf("the other's turn is %s after what %s did", s, c.who)
		}
	}

	code, raw := doAs(t, x, alice.key, "POST", "/api/v0/turns", ask)
	var byKey turnStart
	if code != 202 || json.Unmarshal(raw, &byKey) != nil {
		t.Fatalf("alice asks the team's agent: %d %s", code, raw)
	}
	refused, text := mcpTool(t, x, bob.tools, "ask_agent", ask)
	if refused {
		t.Fatalf("bob's agent asks the team's agent: %s", text)
	}
	byAgent := askedTurn(t, text)

	// Every turn ends, and each result reaches the one that asked.
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, turn := range []string{alice.turn, bob.turn, byKey.Turn, byAgent.Turn} {
		x.waitTurnEnd(turn, "completed")
	}
	waitFor(t, "the result in the session of bob's agent", func() bool { return len(x.heard(bob.session, byAgent.Turn)) > 0 })
	for _, c := range []struct {
		who, bearer, session string
		want                 int
	}{{"alice", alice.key, byKey.Session, 200}, {"bob", bob.key, byAgent.Session, 200}, {"alice", alice.key, byAgent.Session, 404},
		{"bob", bob.key, byKey.Session, 404}, {"root", x.tok, byKey.Session, 200}, {"root", x.tok, byAgent.Session, 200}} {
		if code, raw := doAs(t, x, c.bearer, "GET", "/api/v0/sessions/"+c.session, nil); code != c.want {
			t.Errorf("%s reads session %s: %d %s, want %d", c.who, c.session, code, raw, c.want)
		}
	}

	// The stream from the first event on: bob's last turn is the newest thing in it.
	mark := "bobs-last-word"
	if code, raw := doAs(t, x, bob.key, "POST", "/api/v0/turns", map[string]any{"session": bob.session, "prompt": mark}); code/100 != 2 {
		t.Fatalf("bob's last turn: %d %s", code, raw)
	}
	for who, bearer := range map[string]string{"bob": bob.key, "root": x.tok} {
		got := streamTo(t, x, bearer, mark)
		if holds := strings.Contains(got, alice.session) || strings.Contains(got, alice.turn); holds != (who == "root") {
			t.Errorf("%s's stream holds alice's session: %v", who, holds)
		}
		if !strings.Contains(got, bob.session) {
			t.Errorf("%s's stream lacks bob's session", who)
		}
	}
}

// streamTo is bearer's stream of every event from the first, up to the one that holds mark.
func streamTo(t *testing.T, x *xproc, bearer, mark string) string {
	t.Helper()
	var head struct{ Store string }
	if _, raw := x.get("/api/v0/sessions"); json.Unmarshal(raw, &head) != nil || head.Store == "" {
		t.Fatalf("the record's id: %s", raw)
	}
	req, _ := http.NewRequestWithContext(t.Context(), "GET", x.base+"/api/v0/events?after=0&store="+head.Store, nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got strings.Builder
	for r := bufio.NewReader(resp.Body); ; {
		line, err := r.ReadString('\n')
		got.WriteString(line)
		if strings.Contains(line, mark) {
			return got.String()
		}
		if err != nil {
			t.Fatalf("the stream ended before %q: %v, status %d", mark, err, resp.StatusCode)
		}
	}
}
