package main

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/runner"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
)

type storedEvent struct {
	Kind    string `json:"kind"`
	Session string `json:"session"`
	Agent   string `json:"agent"`
	Folder  string `json:"folder"`
	Hold    string `json:"hold"`
	Error   string `json:"error"`
	Call    string `json:"call"`
	Status  int    `json:"status"`
}

// storedEvents are the store's events of sessions, and its drops. Control's
// own events, in no session (such as runner.enrolled), are left out.
func storedEvents(t *testing.T, st *store.Store) []storedEvent {
	t.Helper()
	recs, err := st.After(0, store.Filter{}, 10000)
	if err != nil {
		t.Fatal(err)
	}
	var out []storedEvent
	for _, r := range recs {
		var e storedEvent
		if err := json.Unmarshal(r.Data, &e); err != nil {
			t.Fatal(err)
		}
		if e.Session == "" && e.Kind != "events.dropped" {
			continue
		}
		out = append(out, e)
	}
	return out
}

// waitFor waits until cond holds, with no limit (testwait).
// held says another process holds the lock at path.
func held(path string) bool { return runner.Locked(path) }

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	testwait.Until(t, what, cond)
}

func mustURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

// codex's wire is the measured codex wiring (codex-cli 0.164.0), with its
// built-in provider pinned: the real home's config.toml may name another
// (review of 0.6.11 slice 5, 2026-12-03).
func TestCodexWire(t *testing.T) {
	t.Parallel()
	h, _ := harness.Get("codex")
	env, args := h.Wire("http://127.0.0.1:8787/s/abc")
	if env != nil || strings.Join(args, " ") != `-c model_provider="openai" -c openai_base_url="http://127.0.0.1:8787/s/abc/backend-api/codex"` {
		t.Fatalf("env %v, args %v", env, args)
	}
}

func TestChildEnvReplacesOnlyNamed(t *testing.T) {
	t.Parallel()
	got := childEnv([]string{"A=1", "ANTHROPIC_BASE_URL=old", "B=2"}, []string{"ANTHROPIC_BASE_URL=new"})
	if strings.Join(got, " ") != "A=1 B=2 ANTHROPIC_BASE_URL=new" {
		t.Fatalf("%v", got)
	}
}
