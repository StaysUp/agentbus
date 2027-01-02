package jobs

import (
	"encoding/json"
	"strings"
	"testing"
)

// RunnerNameOK takes a name only if control takes it as sent: the runner
// sends it in JSON, so what control checks (checkEnroll, and a sign-in's
// checkName) is the name after JSON, which must be the name typed.
func TestRunnerNameOK(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]bool{
		"mac":                                  true,
		"Lakshay's MacBook Air":                true,
		"Mac ✓ 日本":                             true,
		strings.Repeat("n", MaxRunnerName):     true,
		strings.Repeat("日", MaxRunnerName/3):   true, // 126 bytes
		"":                                     false,
		strings.Repeat("n", MaxRunnerName+1):   false,
		strings.Repeat("日", MaxRunnerName/3+1): false, // 129 bytes, 43 runes
		"a\nb":                                 false,
		"a\rb":                                 false,
		"a\tb":                                 false,
		"a\x00b":                               false,
		"a\x7fb":                               false,
		"a\u0085b":                             true, // C1: checkName refuses ASCII controls only
		// Not UTF-8: JSON sends each byte as U+FFFD, so control would read
		// another name (42 bytes) or a longer one it refuses (43 bytes,
		// found in review on #813).
		strings.Repeat("\xff", 42): false,
		strings.Repeat("\xff", 43): false,
		"mac\xc3":                  false,
	} {
		if got := RunnerNameOK(name); got != want {
			t.Errorf("RunnerNameOK(%q) = %v, want %v", name, got, want)
		}
		if !want {
			continue
		}
		b, err := json.Marshal(EnrollRequest{Name: name, Protocol: ProtocolVersion})
		if err != nil {
			t.Fatal(err)
		}
		var sent EnrollRequest
		if err := json.Unmarshal(b, &sent); err != nil {
			t.Fatal(err)
		}
		s := &Server{}
		if sent.Name != name || s.checkEnroll(sent) != "" || !checkName(sent.Name) {
			t.Errorf("RunnerNameOK(%q) is true, but control reads %q (enroll: %q, sign-in ok: %v)",
				name, sent.Name, s.checkEnroll(sent), checkName(sent.Name))
		}
	}
}
