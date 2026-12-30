package redact

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// What every rule is held to where something was taken out of a text (a seam,
// such as a terminal's code): each seam may be read as nothing or as a space,
// each by itself. A byte ErrorText hides in any of those readings is hidden, and
// where no reading hides anything, nothing is.
//
// Seams at two words or more are read all one way, or all the other: a secret
// that needs one word read as nothing and another as a space is not promised
// (seams.go).
//
// oracleHidden is what the readings hide, every one of them or the two that
// read all seams alike, each made one by one: ErrorText's parts on each of
// the 2^n, mapped back to the text. It is for tests only.
func oracleHidden(every bool, text string, seams []int, known ...string) []bool {
	hid := make([]bool, len(text))
	for mask := 0; mask < 1<<len(seams); mask++ {
		if !every && mask != 0 && mask != 1<<len(seams)-1 {
			continue
		}
		var b strings.Builder
		var from []int // the place in text of each byte of the reading, -1 for a space put in
		last := 0
		for k, p := range seams {
			b.WriteString(text[last:p])
			for i := last; i < p; i++ {
				from = append(from, i)
			}
			if mask>>k&1 == 1 {
				b.WriteByte(' ')
				from = append(from, -1)
			}
			last = p
		}
		b.WriteString(text[last:])
		for i := last; i < len(text); i++ {
			from = append(from, i)
		}
		for _, p := range find(b.String(), how{rest: rest, errorText: true}, known...).merged() {
			for i := p[0]; i < p[1]; i++ {
				if from[i] >= 0 {
					hid[from[i]] = true
				}
			}
		}
	}
	return hid
}

// oneWord says seams all stand in or at the ends of one word of text.
func oneWord(text string, seams []int) bool {
	return len(seams) == 0 || !strings.ContainsAny(text[seams[0]:seams[len(seams)-1]], " \t\n")
}

// seamHidden is what ErrorTextAtSeams hides of text, byte by byte.
func seamHidden(text string, seams []int, known ...string) []bool {
	hid := make([]bool, len(text))
	for _, p := range findAtSeams(text, seams, known...) {
		for i := p[0]; i < p[1]; i++ {
			hid[i] = true
		}
	}
	return hid
}

// showSeams is text with | at each seam and the bytes of hid in capitals of
// brackets: a{b}c, for a failure's message.
func showSeams(text string, seams []int, hid []bool) string {
	var b strings.Builder
	k := 0
	for i := 0; i <= len(text); i++ {
		for k < len(seams) && seams[k] == i {
			b.WriteByte('|')
			k++
		}
		if i == len(text) {
			break
		}
		if hid[i] && (i == 0 || !hid[i-1]) {
			b.WriteByte('{')
		}
		b.WriteByte(text[i])
		if hid[i] && (i == len(text)-1 || !hid[i+1]) {
			b.WriteByte('}')
		}
	}
	return b.String()
}

// Invented credentials of each kind the set knows, remembered once for the
// oracle's samples: a long value, a short one (a credential header's), a
// value beside its name (a pair), and a value known by its sum.
const (
	oracleLong   = "FAKEoracleLong0123456789"
	oracleShort  = "FAKEc0de12"
	oraclePairV  = "q7w8e9"
	oracleHashed = "0123456789abcdef0123456789abcdef0123456789abcdeffedcba9876543210"
	oracleArg    = "FAKEcallerArg99"
)

func init() {
	Known.Remember(oracleLong)
	Known.RememberCredential(oracleShort)
	Known.RememberPair("X-Fake-Sid", ':', oraclePairV)
	sum := sha256.Sum256([]byte(oracleHashed))
	Known.PinHash(hex.EncodeToString(sum[:]))
}

// shortPair names the sample of a value under 8 characters, known only by the
// name before it: its word read alone lacks the name, so a mix does not find it.
const shortPair = "a known value beside its name"

// oracleRules are a sample of every rule that knows a secret by its place or
// its value, each written as a person would meet it.
var oracleRules = []struct{ rule, text string }{
	{"a known value", oracleLong},
	{"a short known value", oracleShort},
	{shortPair, "X-Fake-Sid: " + oraclePairV},
	{"a known value beside its name, after a scheme", "X-Fake-Sid: Bearer " + oraclePairV},
	{"a value known by its sum", oracleHashed},
	{"a caller's value", oracleArg},
	{"a name", "api_key=FAKEvalue"},
	{"a JSON name", `"token": "FAKEvalue"`},
	{"a header line", "X-Api-Key: FAKEvalue"},
	{"a flag", "--password FAKEvalue"},
	{"a quoted flag", `["mysql", "--password", "FAKEvalue"]`},
	{"a quoted flag, single quotes", `'--token', 'FAKEvalue'`},
	{"a quoted flag, escaped quotes", `[\"--token\",\"FAKEvalue\"]`},
	{"a quoted flag, then another", `one of '--token', '--password' is required`},
	{"Bearer", "Bearer FAKEtoken0123456789"},
	{"Bearer, a short credential", "Bearer FAKEtok"},
	{"Basic", "Basic dXNlcjpwYXNz"},
	{"a prose word, then a credential", "Bearer token FAKE0123"},
	{"a prose word and a quote, then a credential", `Basic auth: "FAKE0123"`},
	{"a dash, then a credential", "Bearer token - FAKE0123"},
	{"a challenge's parameter", `Bearer realm="api"`},
	{"a URL's password", "https://user:FAKEpass@example.com/"},
	{"a shared access signature", "https://acct.blob.example.net/c?sv=1&sig=FAKEsig0123"},
	{"a private key cut at its start", "MIIEFAKE\n-----END PRIVATE KEY-----"},
}

// oraclePlain are texts that hold no secret.
var oraclePlain = []string{
	"region ASIAPACIFICREGIONSERVERS is down",
	"Bearer tokens are disabled",
	"Basic authentication failed",
	"mean_abs_percentage_error rose",
	"max_tokens=4096",
	"unknown flag --verbose",
	`option '--token' is required`,
	"commit 0123456789abcdef0123456789abcdef01234567",
}

// insidePlaces are up to n places inside s, 0 and len(s) left out: the first
// and last byte's edges, the places where a word meets a symbol or a space,
// and the middle, spread evenly when there are more.
func insidePlaces(s string, n int) []int {
	set := map[int]bool{1: true, len(s) / 2: true, len(s) - 1: true}
	for i := 1; i < len(s); i++ {
		if wordByte(s[i-1]) != wordByte(s[i]) {
			set[i] = true
		}
	}
	var all []int
	for i := 1; i < len(s); i++ {
		if set[i] {
			all = append(all, i)
		}
	}
	if len(all) <= n {
		return all
	}
	out := make([]int, 0, n)
	for k := range n {
		out = append(out, all[k*(len(all)-1)/(n-1)])
	}
	return out
}

// oracleCases calls f with each text the oracle reads for core: a word glued
// on each side or not, and the seams of every set of places before core,
// inside it and after it.
func oracleCases(core string, f func(text string, seams []int)) {
	for _, left := range []string{"x ", "x bad"} {
		for _, right := range []string{" y", "suffix y"} {
			text := left + core + right
			places := []int{len(left)}
			for _, p := range insidePlaces(core, 4) {
				places = append(places, len(left)+p)
			}
			places = append(places, len(left)+len(core))
			for mask := 0; mask < 1<<len(places); mask++ {
				var seams []int
				for k, p := range places {
					if mask>>k&1 == 1 {
						seams = append(seams, p)
					}
				}
				f(text, seams)
			}
		}
	}
}

// checkOracle holds ErrorTextAtSeams to oracleHidden on every case of core.
func checkOracle(t *testing.T, name, core string, known ...string) {
	t.Helper()
	failed := 0
	oracleCases(core, func(text string, seams []int) {
		any := oracleHidden(true, text, seams, known...)
		want, got := any, seamHidden(text, seams, known...)
		if name == shortPair || !oneWord(text, seams) {
			want = oracleHidden(false, text, seams, known...)
		}
		some := slices.Contains(any, true)
		for i := range want {
			if want[i] && !got[i] || got[i] && !some {
				if failed++; failed <= 3 {
					t.Errorf("%s:\n got  %q\n want %q", name, showSeams(text, seams, got), showSeams(text, seams, want))
				}
				return
			}
		}
	})
	if failed > 3 {
		t.Errorf("%s: %d more cases differ", name, failed-3)
	}
}

// Every row of Shapes and every rule, with seams before, inside and after
// it, and words glued on: all that some reading hides is hidden, and nothing
// where none does. A new row is read from Shapes and needs a sample (shapeSamples).
func TestSeamsHideWhatSomeReadingHides(t *testing.T) {
	for _, sh := range Shapes {
		key, ok := shapeSamples[sh.Name]
		if !ok {
			t.Errorf("shape %q has no sample", sh.Name)
			continue
		}
		t.Run(sh.Name, func(t *testing.T) {
			t.Parallel()
			checkOracle(t, sh.Name, key)
		})
	}
	for _, r := range oracleRules {
		t.Run(r.rule, func(t *testing.T) {
			t.Parallel()
			checkOracle(t, r.rule, r.text, oracleArg)
		})
	}
	for _, s := range oraclePlain {
		t.Run(s, func(t *testing.T) {
			t.Parallel()
			checkOracle(t, s, s)
		})
	}
}

// A plain text with a code before or after any of its words keeps every
// byte: no reading of it holds a secret.
func TestSeamsAtWordEdgesKeepPlainText(t *testing.T) {
	for _, s := range oraclePlain {
		var edges []int
		for i := 0; i <= len(s); i++ {
			if i == 0 || i == len(s) || (s[i-1] == ' ') != (s[i] == ' ') {
				edges = append(edges, i)
			}
		}
		if got := ErrorTextAtSeams(s, edges); got != s {
			t.Errorf("%q at %v gives %q", s, edges, got)
		}
	}
}

// The oracle itself: a seam read as a space finds a key a glued word hid,
// and one read as nothing finds a key a seam split.
func TestOracleReadsEveryReading(t *testing.T) {
	text := "badghp_FAKEfake0123456789FAKEfake0123456789 x"
	hid := oracleHidden(true, text, []int{3, 20})
	if got := showSeams(text, []int{3, 20}, hid); got != "bad|{ghp_FAKEfake01234|56789FAKEfake0123456789} x" {
		t.Errorf("got %s", got)
	}
	if fmt.Sprint(oracleHidden(true, "plain", nil)) != "[false false false false false]" {
		t.Error("a plain text is hidden")
	}
}
