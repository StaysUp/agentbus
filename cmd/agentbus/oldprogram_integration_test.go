//go:build integration

package main

import (
	"net/http"
	"strings"
	"testing"
)

// An agent whose program is older than a turn runs on is refused with 400 and
// a reply that says the version found, the one needed and how to install it,
// as a missing program is. Before, opencode 1.19.6 took the turn and ended it
// with its own usage text, since 1.x takes no --standalone (#347). The
// program here is the fake agent, which answers --version from
// ABTEST_FAKE_VERSION.
func TestRunOldProgramIsRefused(t *testing.T) {
	t.Setenv("AB_TEST_OR_KEY", "test-key-value-347")
	const want = "agent opencode cannot start: the opencode on this machine is version 1.19.6, and a turn needs OpenCode 2 or later. " +
		"Install OpenCode 2 or later (curl -fsSL https://opencode.ai/v2/install | bash), then try again."
	for _, tc := range []struct {
		version string
		refused bool
	}{{"1.19.6", true}, {"2.1.1", false}} {
		t.Run(tc.version, func(t *testing.T) {
			t.Setenv("ABTEST_FAKE_VERSION", tc.version)
			home := t.TempDir()
			svc := openRouterService(t, home, "http://127.0.0.1:1/api")
			tok := readToken(t, home)
			code, ag := sendAPI(t, svc, tok, "POST", "/api/v0/agents", map[string]any{"mode": "direct", "name": "OC",
				"harness": "opencode", "access": "openrouter", "model": "deepseek/deepseek-v4.1-flash", "key_env": "AB_TEST_OR_KEY"})
			if code != http.StatusCreated {
				t.Fatalf("create: %d %v", code, ag)
			}
			code, out, raw := postRun(t, svc, tok, map[string]any{"agent": ag["id"], "folder": t.TempDir(), "prompt": "hi"})
			if tc.refused {
				if msg, _ := out["error"].(string); code != http.StatusBadRequest || msg != want {
					t.Fatalf("%d %s, want 400 %q", code, raw, want)
				}
				return
			}
			session, _ := out["session"].(string)
			if code/100 != 2 || session == "" || strings.Contains(raw, "cannot start") {
				t.Fatalf("%d %s, want the turn started", code, raw)
			}
			waitClosed(t, svc.store, session)
		})
	}
}
