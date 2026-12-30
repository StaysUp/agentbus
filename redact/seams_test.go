package redact

import (
	"strings"
	"testing"
)

// At a seam, where a terminal's code was taken out, every row counts with no
// border: a code before the key with a word glued on, a code inside it, a
// code after it with a word glued on, and all three (review of #345's fix,
// the second time this area was found open). Each case is walked for every
// row, so a new row is held to it with no case written for it.
func TestEveryShapeCountsAtASeam(t *testing.T) {
	for _, sh := range Shapes {
		key := shapeSamples[sh.Name]
		if key == "" || strings.Contains(key, "\n") {
			continue // the PEM block has no border to lose
		}
		k := len(key) / 2
		for _, c := range []struct {
			name  string
			text  string
			seams []int
		}{
			{"a word glued before", "bad" + key + " x", []int{3}},
			{"split inside", "x " + key + " x", []int{2 + k}},
			{"a word glued after", "x " + key + "suffix", []int{2 + len(key)}},
			{"all three", "bad" + key + "suffix", []int{3, 3 + k, 3 + len(key)}},
		} {
			got := ErrorTextAtSeams(c.text, c.seams)
			if strings.Contains(got, key[:k]) || strings.Contains(got, key[k:]) || !strings.Contains(got, Marker) {
				t.Errorf("%s, %s: %q gives %q", sh.Name, c.name, c.text, got)
			}
		}
	}
}

// The case review found: neither code alone makes a border once removed,
// so no single reading of the text found the key.
func TestAnAWSKeyBetweenTwoCodesIsHidden(t *testing.T) {
	text := "AKIAFAKEFAKEFAKE1234suffix" // AKIA\x1b[31mFAKEFAKEFAKE1234\x1b[0msuffix
	if got := ErrorTextAtSeams(text, []int{4, 20}); strings.Contains(got, "FAKE") {
		t.Errorf("got %q", got)
	}
}

// A seam away from a match gives no border-free match; and with no seam the
// text reads as ErrorText reads it, marks and all.
func TestASeamCountsOnlyAgainstAMatch(t *testing.T) {
	for _, c := range []struct {
		text  string
		seams []int
	}{
		{"badghp_FAKEfake0123456789FAKEfake0123 x", []int{1}},
		{"region ASIAPACIFICREGIONSERVERS is down", []int{0, 39}},
		{"mean_abs_percentage_error and more", []int{4}},
	} {
		if got, want := ErrorTextAtSeams(c.text, c.seams), ErrorText(c.text); got != want {
			t.Errorf("%q at %v gives %q, ErrorText %q", c.text, c.seams, got, want)
		}
	}
	for _, s := range []string{`{"count":12345678901234567890}`, "Bearer FAKEtoken0123456789", "plain"} {
		if got, want := ErrorTextAtSeams(s, nil, "12345678"), ErrorText(s, "12345678"); got != want {
			t.Errorf("%q: %q, ErrorText %q", s, got, want)
		}
	}
}
