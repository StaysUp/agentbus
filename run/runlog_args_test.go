package run

import (
	"slices"
	"testing"

	"github.com/staysup/agentbus/harness"
)

// A run log's header keeps every argument but the prompt. claude, codex and
// opencode read the prompt on stdin, so their last argument is a real one
// (claude's --model value, codex's "-") and stays; agy takes the prompt last,
// so that one is left out (#516).
func TestLoggedArgsLeaveOutOnlyThePrompt(t *testing.T) {
	spec := harness.Turn{Prompt: "the prompt", Model: "opus"}
	for _, name := range []string{"claude", "codex", "opencode", "agy"} {
		h := hn(name)
		all := h.Args(spec)
		got := loggedArgs(h, spec, all)
		if slices.Contains(got, spec.Prompt) {
			t.Errorf("%s: the prompt is in the logged args %q", name, got)
		}
		if _, stdin := harness.StdinPrompt(h, spec); stdin && !slices.Equal(got, all) {
			t.Errorf("%s: logged %q, want every argument %q", name, got, all)
		}
		if _, stdin := harness.StdinPrompt(h, spec); !stdin && !slices.Equal(got, all[:len(all)-1]) {
			t.Errorf("%s: logged %q, want all but the prompt of %q", name, got, all)
		}
	}
	if got := loggedArgs(hn("claude"), spec, nil); len(got) != 0 {
		t.Errorf("no args: %q", got)
	}
}
