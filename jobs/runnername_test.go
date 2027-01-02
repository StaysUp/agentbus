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
		"a\u0085b":                             false, // C1 control character
		"a\u009bb":                             false, // C1 CSI
		"a\u2028b":                             false, // line separator
		"a\u2029b":                             false, // paragraph separator
		"a\u202eb":                             false, // right-to-left override
		"a\u2066b\u2069":                       false, // bidirectional isolate
		"a\u200bb":                             false, // zero-width space
		"a\ufeffb":                             false, // BOM / zero-width no-break space
		"\u2060":                               false, // word joiner only
		"a\u2060b":                             false, // word joiner
		"a\ufffdb":                             false, // what JSON decoding makes of an invalid byte
		"   ":                                  false, // blank whitespace
		"\u00a0":                               false, // non-breaking space only
		"👨\u200d👩\u200d👧-mac":                  true,  // ZWJ emoji keeps working
		"خادم-1":                               true,  // RTL script keeps working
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
		s := &Server{}
		if !want {
			if s.checkEnroll(EnrollRequest{Name: name, Protocol: ProtocolVersion}) == "" {
				t.Errorf("RunnerNameOK(%q) is false, but checkEnroll accepted it", name)
			}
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
		if sent.Name != name || s.checkEnroll(sent) != "" || !checkName(sent.Name) {
			t.Errorf("RunnerNameOK(%q) is true, but control reads %q (enroll: %q, sign-in ok: %v)",
				name, sent.Name, s.checkEnroll(sent), checkName(sent.Name))
		}
	}
}
