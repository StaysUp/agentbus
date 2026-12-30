package run

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/redact"
)

// One test for each finding of the reviews of #952 about a terminal's codes
// in an error, named by what leaked or what was lost; the rest are in
// redact's leaks_test.go. Every value is made up.

// Round 1, 3: a code inside an AWS key id and another against its end, so
// neither reading of both codes alike found it.
func TestLeakedAnAWSKeyBetweenTwoCodes(t *testing.T) {
	for _, s := range []string{
		"AKIA\x1b[31mFAKEFAKEFAKE1234\x1b[0msuffix",
		"AKIA\x1b(BFAKEFAKEFAKE1234\x1b(Bsuffix",
		"AKIA\u009b31mFAKEFAKEFAKE1234\u009b0msuffix",
		"AKIA\x1b]8;;https://example.com/\x1b\\FAKEFAKEFAKE1234\x1b]8;;\x1b\\suffix",
	} {
		if got := errorTail([]byte(s), false); strings.Contains(got, "FAKE") {
			t.Errorf("errorTail(%q) = %q", s, got)
		}
	}
}

// Round 1, 5: parts of a JSON number were hidden and the rest shown.
func TestLeakedPartsOfAJSONNumber(t *testing.T) {
	got := errorTail([]byte(`{"count":12345678901234567890}`), false, "12345678")
	if got != `{"count":"[hidden]"}` {
		t.Errorf("got %q", got)
	}
}

// Round 1, 6: a raw 8-bit CSI byte became U+FFFD before it was read as a
// code, and its "0m" stood between a name and its "=".
func TestLeakedAValueAfterARawCSIByte(t *testing.T) {
	if got := errorTail([]byte("token\x9b0m=FAKEvalue"), false); strings.Contains(got, "FAKE") {
		t.Errorf("got %q", got)
	}
}

// Round 2, 1: a short known value, a credential after Bearer and a flag's
// value, each with a code against it, were shown whole.
func TestLeakedValuesWithACodeAgainstThem(t *testing.T) {
	redact.Known.RememberCredential("FAKEr2f1")
	for _, s := range []string{
		"tag\x1b[31mFAKEr2f1\x1b[0msuffix",
		"Bearer\x1b[0mFAKEtoken0123456789",
		"--password\x1b[0mFAKEvalue",
	} {
		if got := errorTail([]byte(s), false); strings.Contains(got, "FAKE") {
			t.Errorf("errorTail(%q) = %q", s, got)
		}
	}
}

// Round 2, 4: a coloured ordinary word lost part of itself, as one end of
// the match at a code dropped the check of its other end.
func TestLostPartOfAColouredWord(t *testing.T) {
	s := "region \x1b[31mASIAPACIFICREGIONSERVERS\x1b[0m is down"
	if got, want := errorTail([]byte(s), false), "region ASIAPACIFICREGIONSERVERS is down"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
