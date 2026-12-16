package harness

import "testing"

// A harness's known failure shows its plain words. Any other line, and the
// same line from a harness that does not list it, passes unchanged. agy
// lists none since 0.6.11: "Eligibility check failed" came from the stand-in
// control gave it, and agy on its own login passes that check (slice 3,
// 2026-12-02), so the line now shows as agy wrote it.
func TestPlain(t *testing.T) {
	const line = "Eligibility check failed: failed to fetch user info: 401 Unauthorized"
	known := Info{Failures: []Failure{{Match: "failed to fetch user info: 401", Say: "plain words"}}}
	if got := known.Plain(line); got != "plain words" {
		t.Errorf("a known failure reads %q, want its plain words", got)
	}
	agy, _ := Get("agy")
	claude, _ := Get("claude")
	for _, c := range []struct{ name, line, got string }{
		{"agy's eligibility line", line, agy.Info().Plain(line)},
		{"another line", "error: invalid model selection", known.Plain("error: invalid model selection")},
		{"the line from claude", line, claude.Info().Plain(line)},
		{"no line", "", known.Plain("")},
	} {
		if c.got != c.line {
			t.Errorf("%s reads %q, want it unchanged", c.name, c.got)
		}
	}
}
