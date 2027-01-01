package run

import (
	"strings"
	"testing"
)

// A prompt of white space alone is refused where it is asked for: taken, it
// ended the session, as the vendor refused every later turn's history.
func TestPromptOK(t *testing.T) {
	for _, tc := range []struct {
		name, prompt string
		want         bool
	}{
		{"text", "hi", true},
		{"text with white space around it", "\n  hi \t", true},
		{"at the limit", strings.Repeat("a", MaxPrompt), true},
		{"over the limit", strings.Repeat("a", MaxPrompt+1), false},
		{"NUL", "a\x00b", false},
		{"empty", "", false},
		{"a space", " ", false},
		{"line breaks and tabs", " \r\n\t", false},
		{"a no-break space", "\u00a0", false},
	} {
		if got := PromptOK(tc.prompt); got != tc.want {
			t.Errorf("%s: PromptOK = %v, want %v", tc.name, got, tc.want)
		}
	}
}
