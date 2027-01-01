//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/packages/packagestest"
)

// The rules of the keys above an agent's reach its turns, with control and a
// runner two processes: from the top down, then the agent's role, by the tool's
// instruction flag (Claude Code) or at the head of the turn's message (Antigravity).
// The record holds what each turn was told, a session's next turn too. A change reaches the next turn. The agent's key is not told
// its own, and a key cannot change those it is under. Over 64 KiB in all, the turn
// ends failed and says so, and nothing runs.
func TestXProcRulesFromTheKeysAbove(t *testing.T) {
	t.Parallel()
	x := startServer(t)
	x.setAgentEnv("ABTEST_FAKE_STDOUT=done")
	x.setModelKey("gemini", "AIzaFakeKeyForTheTest0123456789abcdef")
	x.addRunner("far", realTemp(t))
	x.waitFolders(1)
	f := x.folders()[0]

	type keyView struct {
		ID      string
		Version int
	}
	read := func(path string) (k keyView) {
		t.Helper()
		if code, raw := x.get("/api/v0/keys/" + path); code != 200 || json.Unmarshal(raw, &k) != nil || k.ID == "" {
			t.Fatalf("GET key %s: %d %s", path, code, raw)
		}
		return k
	}
	setRules := func(id, text string) {
		t.Helper()
		if code, raw := x.do("PATCH", "/api/v0/keys/"+id, map[string]any{"version": read(id).Version, "rules": text}); code != 200 {
			t.Fatalf("the rules of %s: %d %s", id, code, raw)
		}
	}
	root := read("me").ID
	mid, midKey := keyBelow(t, x, x.tok, "mid")
	low, lowKey := keyBelow(t, x, midKey, "low")

	make := func(harness, access, file string) (id, key string) {
		t.Helper()
		code, raw := doAs(t, x, lowKey, "POST", "/api/v0/agents", packagestest.Fields(map[string]any{"harness": harness, "name": harness + " builder",
			"access": access, "mode": "direct", "home": "agent", "description": "Builds what is asked.", "memory": map[string]string{file: "Own text.\n"}}))
		var a struct {
			ID    string
			KeyID string `json:"key_id"`
		}
		if code != 201 || json.Unmarshal(raw, &a) != nil || a.KeyID == "" {
			t.Fatalf("the %s agent: %d %s", harness, code, raw)
		}
		return a.ID, a.KeyID
	}
	start := func(agent string) (st turnStart) {
		t.Helper()
		code, raw := x.post("/api/v0/turns", map[string]any{"folder_ref": f.Ref, "agent": agent, "prompt": "work"})
		if code/100 != 2 || json.Unmarshal(raw, &st) != nil {
			t.Fatalf("a turn of %s: %d %s", agent, code, raw)
		}
		return st
	}
	// told is what the record says a new turn of agent was told of its instructions.
	told := func(agent string) string {
		t.Helper()
		st := start(agent)
		x.waitTurnEnd(st.Turn, "completed")
		for _, ev := range x.sessionEvents(st.Session) {
			if ev.Kind == event.ContextAdded {
				for _, p := range ev.Added {
					if p.Kind == event.AddedInstructions {
						return p.Text
					}
				}
			}
		}
		return ""
	}
	setRules(root, "Root rule one.")
	setRules(mid, "Mid rule one.")
	claude, claudeKey := make("claude", "subscription", "CLAUDE.md")
	agy, agyKey := make("agy", "api", "GEMINI.md")
	setRules(claudeKey, "Never told to its own.")
	setRules(agyKey, "Never told to its own.")
	inOrder := func(name, text string, parts ...string) {
		t.Helper()
		rest := text
		for _, p := range parts {
			_, after, ok := strings.Cut(rest, p)
			if !ok {
				t.Fatalf("%s: %q is not in its place in %q", name, p, text)
			}
			rest = after
		}
		if strings.Contains(text, "Never told") || strings.Contains(text, "rule one") && strings.Contains(text, "rule two") {
			t.Errorf("%s: told what it should not be: %q", name, text)
		}
	}
	file := filepath.Join(x.runnerHomes["far"], "work", "homes", "agents", agy, ".gemini", "GEMINI.md")
	session := ""
	for _, n := range []string{"one", "two"} {
		if n == "two" {
			setRules(root, "Root rule two.")
			setRules(mid, "Mid rule two.")
		}
		want := []string{root, "Root rule " + n, mid, "Mid rule " + n, "Builds what is asked."}
		inOrder("claude, "+n, told(claude), want...)
		inOrder("agy, "+n, told(agy), want...)
		if b, err := os.ReadFile(file); err != nil || string(b) != "Own text.\n" {
			t.Errorf("agy's own file holds %q, %v: the rules are in the message only", b, err)
		}
		// One session over both, so its second turn is a next one.
		body := map[string]any{"session": session, "prompt": "go on"}
		if session == "" {
			body = map[string]any{"folder_ref": f.Ref, "agent": agy, "prompt": "go on"}
		}
		code, raw := x.post("/api/v0/turns", body)
		var st turnStart
		if code/100 != 2 || json.Unmarshal(raw, &st) != nil {
			t.Fatalf("a turn of the session: %d %s", code, raw)
		}
		x.waitTurnEnd(st.Turn, "completed")
		session = st.Session
		for _, ev := range x.sessionEvents(session) {
			if ev.Turn == st.Turn && ev.Kind == event.TurnStarted {
				if ev.Text != "go on" {
					t.Errorf("the record's prompt is %q", ev.Text)
				}
				inOrder("agy's message, "+n, ev.Context, want...)
			}
		}
	}

	// A key below changes none it is under, and reads them.
	for _, id := range []string{root, mid} {
		if code, raw := doAs(t, x, lowKey, "PATCH", "/api/v0/keys/"+id, map[string]any{"version": read(id).Version, "rules": ""}); code != http.StatusNotFound {
			t.Errorf("low changes the rules of %s: %d %s, want 404: it sees no such key", id, code, raw)
		}
	}
	if code, raw := doAs(t, x, lowKey, "GET", "/api/v0/keys/me", nil); code != 200 || !strings.Contains(string(raw), "Root rule two.") || !strings.Contains(string(raw), "Mid rule two.") {
		t.Errorf("low reads the rules above it: %d %s", code, raw)
	}

	// Four keys with all a key holds: with the texts around them, over 64 KiB.
	above, aboveKey := low, lowKey
	setRules(low, strings.Repeat("x", 16<<10))
	for range 3 {
		above, aboveKey = keyBelow(t, x, aboveKey, "deeper")
		setRules(above, strings.Repeat("x", 16<<10))
	}
	deep := agentAs(t, x, aboveKey, "Deep")
	st := start(deep)
	x.waitTurnEnd(st.Turn, "failed")
	if _, why := x.turnOf(st.Turn); !strings.Contains(why, "a turn is told at most 65536 (64 KiB)") || strings.Contains(why, "xxx") {
		t.Errorf("the turn over 64 KiB says %q", why)
	}

	// Two such keys: less than 64 KiB, and told whole to both tools.
	setRules(mid, strings.Repeat("x", 16<<10))
	for _, agent := range []string{claude, agy} {
		if got := told(agent); len(got) < 32<<10 {
			t.Errorf("%s was told %d bytes of them", agent, len(got))
		}
	}
}
