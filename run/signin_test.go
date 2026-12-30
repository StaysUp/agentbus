package run

import (
	"testing"

	"github.com/staysup/agentbus/harness"
)

func TestSignInRanOutWithoutABox(t *testing.T) {
	for _, c := range []struct{ name, line, command string }{
		{"claude", "OAuth access token has expired.", "claude auth login"},
		{"codex", "Your authentication token has expired.", "codex login"},
	} {
		h, ok := harness.Get(c.name)
		if !ok {
			t.Fatalf("no harness %s", c.name)
		}
		info := h.Info()
		got := signInRanOut(info, c.line, "build-box", false, true, false)
		want := info.Label + "'s login ran out on build-box. Run `" + c.command + "` there, then send again."
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}
