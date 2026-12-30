package redact

import (
	"strings"
	"testing"
)

// One test for each finding of the reviews of #952 that did not need a
// terminal's code (those are in run's leaks_test.go), named by what leaked
// or what was lost. Every value is made up.

// Round 1, 1: Node's util.inspect writes an argument that holds both quotes
// in backticks, and Python a bytes argument with b in front.
func TestLeakedAQuotedFlagsValueInBackticksOrBytes(t *testing.T) {
	for _, s := range []string{
		"{ spawnargs: [ '--password', `FAKE'with\"quotes` ] }",
		"Command '[b'printf', b'--password', b'FAKEvalue']' returned non-zero exit status 1.",
	} {
		if got := ErrorText(s); strings.Contains(got, "FAKE") {
			t.Errorf("ErrorText(%q) = %q", s, got)
		}
	}
}

// Round 1, 2: a password that starts with two dashes, as Go's flag package
// takes it for a string flag's value.
func TestLeakedAPasswordThatLooksLikeAFlag(t *testing.T) {
	if got := ErrorText(`["--password","--FAKEvalue"]`); strings.Contains(got, "FAKE") {
		t.Errorf("got %q", got)
	}
}

// Round 1, 4: String hid the word that says what went wrong after the
// scheme, and package checks and integration answers refused for it.
func TestLostTheWordAfterTheSchemeInString(t *testing.T) {
	for _, s := range []string{"Basic required", "Bearer unsupported", "Bearer rejected"} {
		if got := String(s); got != s {
			t.Errorf("String(%q) = %q", s, got)
		}
	}
}

// Round 1, 7: SECURITY.md said no prefix counts inside a longer word; four
// rows count anywhere, and the text says so. The row does.
func TestLeakedNothingOfAPrefixInsideAWord(t *testing.T) {
	if got := String("worddckr_pat_FAKEfake0123456789"); got != "word"+Marker {
		t.Errorf("got %q", got)
	}
}

// Round 2, 2: a quote inside a double-quoted argument, or an escaped one,
// was taken for its end, and the value for another option.
func TestLeakedAPasswordWithAQuoteInsideAfterAFlag(t *testing.T) {
	for _, s := range []string{
		`["--password","--fake'FAKEvalue"]`,
		`["--password","--fake\"FAKEvalue"]`,
		`{"error":"[\"--password\",\"--fake\\\"FAKEvalue\"]"}`,
	} {
		if got := ErrorText(s); strings.Contains(got, "FAKE") {
			t.Errorf("ErrorText(%q) = %q", s, got)
		}
	}
}

// Round 2, 3: a credential's padding and closing quote taken for a
// challenge's parameter, and "unsupported=" for the prose word.
func TestLeakedACredentialEndingInPadding(t *testing.T) {
	for _, s := range []string{`refused "Bearer abcdefghijk="`, "Bearer unsupported="} {
		if got := ErrorText(s); !strings.Contains(got, Marker) || strings.Contains(got, "abcdefghijk") || strings.Contains(got, "unsupported") {
			t.Errorf("ErrorText(%q) = %q", s, got)
		}
	}
}

// Round 3: a credential after more than one word of the list, after a word
// with a mark right after it, or in quotes, stayed.
func TestLeakedACredentialFurtherOnInTheLine(t *testing.T) {
	for in, want := range map[string]string{
		"Bearer token is FAKEvalue":              "Bearer token is " + Marker,
		"Basic authentication: FAKEvalue":        "Basic authentication: " + Marker,
		"Bearer token - FAKEvalue":               "Bearer token - " + Marker,
		`Bearer token "FAKEvalue" is invalid`:    `Bearer token "` + Marker + `" is invalid`,
		`{"error":"Bearer token \"FAKEvalue\""}`: `{"error":"Bearer token \"` + Marker + `"}`,
	} {
		if got := ErrorText(in); strings.Contains(got, "FAKE") || !strings.HasPrefix(got, strings.TrimSuffix(want, `"}`)) {
			t.Errorf("ErrorText(%q) = %q, want %q", in, got, want)
		}
	}
}

// Round 4: what stayed, or was lost, with a terminal's code taken out at seams.
func TestLeakedAtSeams(t *testing.T) {
	const aws = "AKIAFAKEFAKEFAKE1234"
	token := shapeSamples["an AgentBus token"]
	for _, c := range []struct {
		name, text string
		seams      []int
		known      []string
		secret     string
	}{
		{"a key inside what looked like one", "AKIAAAAA" + aws, []int{8}, nil, aws},
		{"an escape a code split", "Bearer%20FAKEvalue", []int{8}, nil, "FAKEvalue"},
		{"a token's escape a code split", `\u0061` + token[1:], []int{3}, nil, token[4:]},
		{"a known value with a space", "FAKEvalue", []int{4}, []string{"FAKE value"}, "FAKE"},
		{"a scheme, its value split", "Bearer FAKEvalue", []int{6, 11}, nil, "value"},
		{"a flag glued to a word, split twice", "x--password=FAKEvalue", []int{1, 5}, nil, "FAKE"},
		{"a name between two codes, its value apart", "badpassword: FAKEvalue", []int{3, 7}, nil, "FAKE"},
		{"a word with many codes", "abcdefghij", []int{1, 2, 3, 4, 5, 6, 7}, nil, "abcdefghij"},
	} {
		if got := ErrorTextAtSeams(c.text, c.seams, c.known...); strings.Contains(got, c.secret) {
			t.Errorf("%s: %q at %v gives %q", c.name, c.text, c.seams, got)
		}
	}
	for _, c := range []struct {
		text  string
		seams []int
	}{
		{`{"token":"","message":"ok"}`, []int{4}},
		{"src/a.go:12:3: undefined: x", []int{0, 8, 9, 11, 12, 13}},
		{"region ASIAPACIFICREGIONSERVERS is down", []int{7, 31}},
	} {
		if got := ErrorTextAtSeams(c.text, c.seams); got != c.text {
			t.Errorf("%q at %v lost something: %q", c.text, c.seams, got)
		}
	}
}

// Round 4: the words after a scheme, past a quoted one, a run of punctuation
// or a dash that is no ASCII.
func TestLeakedPastAKeptWord(t *testing.T) {
	for _, s := range []string{
		`Bearer "token" FAKEvalue`,
		`{"error":"Bearer \"token\" FAKEvalue"}`,
		"Bearer token\fFAKEvalue",
		"Bearer " + strings.Repeat("-", 19) + " FAKEvalue",
		"Bearer \u2014 FAKEvalue",
		`Bearer token "" FAKEvalue`,
	} {
		if got := ErrorText(s); strings.Contains(got, "FAKE") {
			t.Errorf("ErrorText(%q) = %q", s, got)
		}
	}
}

// Round 4: a value remembered beside its name was hidden in a package or an
// answer after a stray quote, which refuses it.
func TestLostAPairsValueAfterAStrayQuote(t *testing.T) {
	s := `X-Fake-Sid: " ` + oraclePairV
	if got := String(s); got != s {
		t.Errorf("String(%q) = %q", s, got)
	}
}
