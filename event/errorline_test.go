package event

import (
	"strings"
	"testing"
)

// The error line is the line that says it is an error, else the first that
// is not a list item, never a list's last item, bounded, the same for every
// harness.
func TestErrorLine(t *testing.T) {
	agy := `error: invalid model selection (--model "gemini-2.5-flash-preview-tts" --effort ""): model gemini-2.5-flash-preview-tts is not recognized as a known model or custom model in settings` +
		"\nAvailable models:\n  Gemini 4 Argon (Medium)\n  Gemini 3.8 Flash (Low)\n  Gemini 3.1 Pro (Low)\n"
	long := "Error: " + strings.Repeat("éé ", ErrorLineMax)
	for _, c := range []struct{ in, want string }{
		{agy, strings.SplitN(agy, "\n", 2)[0]},
		{"starting\nError: Eligibility check failed: request failed with status 401\n", "Error: Eligibility check failed: request failed with status 401"},
		{"  ERROR thread panicked\n", "ERROR thread panicked"},
		{"fatal: not a git repository\n", "fatal: not a git repository"},
		{"\nsomething went wrong\n  - detail\n", "something went wrong"},
		{"Available models:\n  Gemini 3.1 Pro (Low)\n", "Available models:"},
		{"  Gemini 3.1 Pro (High)\n  Gemini 3.1 Pro (Low)\n", ""},
		{"•\u00a0Gemini Pro\nRequest failed\n", "Request failed"},
		{"\u3000Gemini Pro\n1.\u202fGemini Flash\n", ""},
		{"- one\n* two\n3. three\n", ""},
		{"errored once, retrying\n", "errored once, retrying"},
		{"", ""},
	} {
		if got := ErrorLine(c.in); got != c.want {
			t.Errorf("ErrorLine(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	got := ErrorLine(long)
	if len(got) > ErrorLineMax || !strings.HasSuffix(got, "…") || strings.ContainsRune(got, '�') || !strings.HasPrefix(got, "Error: é") {
		t.Fatalf("a long line: %d bytes %q", len(got), got)
	}
	// The cut is at white space: no part of a word, which may be a key, is
	// kept.
	if strings.HasSuffix(got, "é…") && !strings.HasSuffix(got, "éé…") {
		t.Fatalf("cut inside a word: %q", got)
	}
	key := "FAKEunprefixedKey0123456789abcdef"
	if got := ErrorLine("Error: " + strings.Repeat("x ", 140) + key); strings.Contains(got, "FAKE") {
		t.Fatalf("a cut kept part of a word: %q", got)
	}
}

// A sentence with a name says it whole, or in plain words when the name makes it
// too long. It is never cut.
func TestNamed(t *testing.T) {
	say := func(name string) string { return "it stopped on " + name + "; send it again" }
	room := ErrorLineMax - len(say(""))
	for _, c := range []struct{ name, want string }{
		{"build-box", "it stopped on build-box; send it again"},
		{strings.Repeat("a", room), "it stopped on " + strings.Repeat("a", room) + "; send it again"},
		{strings.Repeat("a", room+1), "it stopped on the machine; send it again"},
	} {
		if got := Named(c.name, "the machine", say); got != c.want {
			t.Errorf("Named(%d bytes) = %q, want %q", len(c.name), got, c.want)
		}
	}
}
