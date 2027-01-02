package redact

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"testing"
)

// Every value here is made up.

// A value known by its SHA-256 sum only is hidden where it is a run of
// exactly 64 hex digits; a longer or shorter run, or another value, is not.
func TestPinHashHidesTheValueOnly(t *testing.T) {
	const v = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
	sum := sha256.Sum256([]byte(v))
	var s Set
	s.PinHash(hex.EncodeToString(sum[:]))
	s.PinHash("not a sum")
	for in, want := range map[string]string{
		"key=" + v + ".":        "key=" + Marker + ".",
		`{"k":"` + v + `"}`:     `{"k":"` + Marker + `"}`,
		v + "0":                 v + "0",
		v[1:]:                   v[1:],
		strings.ToUpper(v):      strings.ToUpper(v),
		"nothing to hide here.": "nothing to hide here.",
	} {
		if got := s.Hide(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// A known value is hidden wherever it is, whatever its shape, in plain text
// and in JSON however it is escaped, and the JSON stays valid.
func TestKnownValuesHiddenEverywhere(t *testing.T) {
	var s Set
	plain := "FAKE0123456789abcdef0123456789abcdef"
	odd := "FAKE<odd>&key/0123"
	s.Remember(plain, odd)
	s.RememberHeader("Bearer FAKEbearer0123456789")
	if got := s.Hide("key " + plain + " and FAKEbearer0123456789."); got != "key [hidden] and [hidden]." {
		t.Fatalf("Hide %q", got)
	}
	for _, doc := range []string{
		`{"tool_output":"printed ` + plain + `","n":12345678901234}`,
		mustJSON(t, map[string]string{"text": "a " + odd + " b"}), // Go's escaping of < > &
		`{"text":"a FAKE<odd>&key\/0123 b"}`,                      // / escaped as \/
		`{"text":"FAKE0123456789abcdef0123456789abcdef"}`,         // F escaped as F
	} {
		out, changed := s.HideJSON([]byte(doc), nil)
		if !changed || strings.Contains(string(out), "FAKE") || strings.Contains(string(out), `AKE0123`) || !json.Valid(out) {
			t.Errorf("HideJSON(%s) = %s, %v", doc, out, changed)
		}
	}
	if out, changed := s.HideJSON([]byte(`{"text":"nothing here"}`), nil); changed || string(out) != `{"text":"nothing here"}` {
		t.Fatalf("unchanged JSON: %s %v", out, changed)
	}
}

// Only what the rule matches is changed: an own field's value never, a key
// only under a free field, a number never; and a string that held nothing is
// kept byte for byte, escapes and all.
func TestHideJSONByRule(t *testing.T) {
	var s Set
	s.Remember("FAKEvalue0123456789", "1234567890123456e7")
	rule := &JSONRule{Own: map[string]bool{"kind": true}, Free: map[string]bool{"data": true}}
	in := `{"kind":"FAKEvalue0123456789","FAKEvalue0123456789":"x","text":"\nFAKEvalue0123456789",` +
		`"cost":1234567890123456e7,"keep":"aA\n","data":{"FAKEvalue0123456789":["FAKEvalue0123456789"],"kind":"FAKEvalue0123456789"}}`
	want := `{"kind":"FAKEvalue0123456789","FAKEvalue0123456789":"x","text":"\n[hidden]",` +
		`"cost":1234567890123456e7,"keep":"aA\n","data":{"[hidden]":["[hidden]"],"kind":"[hidden]"}}`
	out, changed := s.HideJSON([]byte(in), rule)
	if !changed || string(out) != want || !json.Valid(out) {
		t.Fatalf("HideJSON\n got %s\nwant %s", out, want)
	}
	// No rule: everything, keys included.
	out, _ = s.HideJSON([]byte(`{"FAKEvalue0123456789":{"kind":"FAKEvalue0123456789"}}`), nil)
	if string(out) != `{"[hidden]":{"kind":"[hidden]"}}` {
		t.Fatalf("no rule: %s", out)
	}
	// Not JSON: matched as text.
	if out, _ := s.HideJSON([]byte(`{"cut FAKEvalue0123456789`), nil); string(out) != `{"cut [hidden]` {
		t.Fatalf("not JSON: %s", out)
	}
}

// A header's credential is remembered whatever white space parts it from its
// scheme: a space, a tab, or several of them.
func TestRememberHeaderAnySpace(t *testing.T) {
	for _, header := range []string{
		"Bearer FAKEbearer0123456789",
		"Bearer\tFAKEbearer0123456789",
		"Bearer \t FAKEbearer0123456789",
		"Basic\t\tFAKEbearer0123456789",
		"Bearer FAKEbearer0123456789",
	} {
		var s Set
		s.RememberHeader(header)
		if got := s.Hide("sent FAKEbearer0123456789."); got != "sent [hidden]." {
			t.Errorf("after RememberHeader(%q), Hide = %q", header, got)
		}
	}
}

// What would hide ordinary text is never remembered: a short value, plain
// words such as an event kind or a MIME type, only digits, white space.
func TestNotRememberable(t *testing.T) {
	var s Set
	s.Remember("abc123", "short0123456789", "approval.requested", "application/json", "12345678901234567890", "FAKE value 0123456789")
	s.RememberHeader("X FAKE")
	if s.Bytes() != 0 {
		t.Fatalf("remembered %d bytes", s.Bytes())
	}
	s.Remember(strings.Repeat("K", MaxKnownLen+1))
	if s.Bytes() != 0 {
		t.Fatal("remembered a value past MaxKnownLen")
	}
}

// A value that holds another is hidden whole; the set is bounded by bytes,
// forgetting the oldest first, but never a pinned value.
func TestKnownLongestFirstBoundedPinned(t *testing.T) {
	var s Set
	s.Remember("FAKEinner0123456789", "xxFAKEinner0123456789xx")
	if got := s.Hide("a xxFAKEinner0123456789xx b"); got != "a [hidden] b" {
		t.Fatalf("Hide %q", got)
	}
	var b Set
	b.Pin("FAKEpinned0123456789")
	b.Remember("FAKEfirst0123456789")
	big := strings.Repeat("Z", MaxKnownLen-8)
	for i := range 2 * MaxKnownBytes / MaxKnownLen {
		b.Remember(big + itoa(10000000+i))
	}
	if b.Bytes() > MaxKnownBytes {
		t.Fatalf("%d bytes held, bound %d", b.Bytes(), MaxKnownBytes)
	}
	if got := b.Hide("FAKEpinned0123456789"); got != Marker {
		t.Fatalf("a pinned value was forgotten: %q", got)
	}
	if got := b.Hide("FAKEfirst0123456789"); got == Marker {
		t.Fatal("the oldest value was kept past the bound")
	}
	// Many small values are within the bound: none is forgotten.
	var c Set
	c.Remember("FAKEfirst0123456789")
	for i := range 4096 {
		c.Remember("FAKEvalue" + itoa(10000000+i))
	}
	if got := c.Hide("FAKEfirst0123456789"); got != Marker {
		t.Fatalf("forgotten within the bound: %q", got)
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func mustJSON(t *testing.T, v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// r3#13: nothing under an own field is matched, a list's items and an
// object's strings included.
func TestOwnListsNotMatched(t *testing.T) {
	var s Set
	s.Remember("t_0123456789abcdef01")
	rule := &JSONRule{Own: map[string]bool{"turn": true, "turns": true, "by": true}}
	in := `{"turn":"t_0123456789abcdef01","turns":["t_0123456789abcdef01"],"by":{"turn":"t_0123456789abcdef01","x":["t_0123456789abcdef01"]},"text":"t_0123456789abcdef01"}`
	want := `{"turn":"t_0123456789abcdef01","turns":["t_0123456789abcdef01"],"by":{"turn":"t_0123456789abcdef01","x":["t_0123456789abcdef01"]},"text":"[hidden]"}`
	if out, _ := s.HideJSON([]byte(in), rule); string(out) != want {
		t.Fatalf("HideJSON\n got %s\nwant %s", out, want)
	}
}

// The matcher hides every place each value occurs, one Marker for each run
// of overlapping places, on texts of every kind. (strings.Replacer
// skips a value that starts inside another's match, which left part of it
// shown.)
func TestMatcherHidesEveryPlace(t *testing.T) {
	vals := []string{"FAKEone0123456789", "FAKEtwo0123456789abc", "xxFAKEone0123456789yy", "ZZZZZZZZZZZZZZZZZZZZ"}
	var s Set
	s.Remember(vals...)
	for _, text := range []string{
		"", "FAKEone0123456789", "a FAKEone0123456789 b FAKEtwo0123456789abc c",
		"xxFAKEone0123456789yy", "FAKEone0123456789FAKEone0123456789", strings.Repeat("Z", 45),
		"FAKEone012345678", "é FAKEtwo0123456789abc é", "ZZZZZZZZZZZZZZZZZZZ",
	} {
		// Every place each value occurs; places that overlap are one part,
		// places that only touch are two.
		var parts [][2]int
		for _, v := range vals {
			for k := 0; k+len(v) <= len(text); k++ {
				if text[k:k+len(v)] == v {
					parts = append(parts, [2]int{k, k + len(v)})
				}
			}
		}
		sort.Slice(parts, func(a, b int) bool { return parts[a][0] < parts[b][0] })
		var want strings.Builder
		last := 0
		for k := 0; k < len(parts); {
			from, to := parts[k][0], parts[k][1]
			for k++; k < len(parts) && parts[k][0] < to; k++ {
				to = max(to, parts[k][1])
			}
			want.WriteString(text[last:from] + Marker)
			last = to
		}
		want.WriteString(text[last:])
		if got := s.Hide(text); got != want.String() {
			t.Errorf("Hide(%q) = %q, want %q", text, got, want.String())
		}
	}
}

// CodeRabbit (round 6): a known value that starts inside another known
// value's match is hidden too. Made up.
func TestKnownValuesThatOverlap(t *testing.T) {
	var s Set
	s.Remember("FAKEoverlap0123456789abF", "FAKEfedcba9876543210zz")
	got := s.Hide("x FAKEoverlap0123456789abFAKEfedcba9876543210zz y")
	if strings.Contains(got, "fedcba") || got != "x [hidden] y" {
		t.Fatalf("Hide = %q", got)
	}
	if got := s.Hide("FAKEoverlap0123456789abF and FAKEfedcba9876543210zz"); got != "[hidden] and [hidden]" {
		t.Fatalf("separate values: %q", got)
	}
}

// Tool output and kept bodies are hidden by Hide and HideJSON, not by String.
// An AgentBus key right after a line break or a space written as an escape
// (\n in a string quoted twice or in a body that is not JSON, %0A in a URL)
// is hidden there as it is in the same text unquoted, the JSON stays valid
// and the text around the key stays as it was. Made up.
func TestHidesAnAgentBusKeyAfterAnEscapedSpace(t *testing.T) {
	var s Set
	for _, key := range []string{
		"abp_FAKEfake0123456789FAKEfake0123",
		"abs_FAKEfake0123456789FAKEfake0123",
	} {
		for _, e := range []string{`\n`, `\r\n`, `\t`, `\f`, `\v`, `\u000a`, `\u0020`, `\u00a0`, `%0A`, `%20`} {
			text := "made a key:" + e + key + " and went on"
			want := "made a key:" + e + Marker + " and went on"
			if got := s.Hide(text); got != want {
				t.Errorf("Hide(%q) = %q, want %q", text, got, want)
			}
			// A tool's output that is itself quoted text, inside the JSON of
			// an event or a kept body: decoded, the escape is still written.
			doc := mustJSON(t, map[string]any{"output": text, "n": 1})
			out, changed := s.HideJSON([]byte(doc), nil)
			var back map[string]any
			if err := json.Unmarshal(out, &back); err != nil {
				t.Fatalf("HideJSON(%s) is not JSON: %v\n%s", doc, err, out)
			}
			if !changed || back["output"] != want {
				t.Errorf("HideJSON(%s) = %s, want output %q", doc, out, want)
			}
			// A body that is not JSON whole, as a stream of events is, is
			// matched as plain text: the JSON escape is read as written.
			stream := "event: delta\ndata: {\"text\":\"made a key:" + e + key + "\"}\n\n"
			out, changed = s.HideJSON([]byte(stream), nil)
			if !changed || strings.Contains(string(out), key) {
				t.Errorf("HideJSON(%q) = %q, want the key hidden", stream, out)
			}
		}
	}
	for _, doc := range []string{
		`{"output":"line one\\nline two\\tabs and spaces","n":1}`,
		`{"output":"GET /?q=a%20b%0Aabs_path failed"}`,
		`{"output":"about\\nabs_tolerance is 1e-9"}`,
		"event: delta\ndata: {\"text\":\"line one\\nabout abs_tol\"}\n\n",
	} {
		if out, changed := s.HideJSON([]byte(doc), nil); changed || string(out) != doc {
			t.Errorf("changed:\n in  %s\n got %s", doc, out)
		}
	}
}

// A key known by its SHA-256 sum is a run of exactly 64 hex digits. The hex
// digits of an escape right before it (\u000a, %20, the f of \f) made the
// run longer, so the key stayed. It is hidden as in the same text unquoted;
// an escape that writes no space still joins the run. Made up.
func TestHidesAPinnedSumsKeyAfterAnEscapedSpace(t *testing.T) {
	const v = "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
	sum := sha256.Sum256([]byte(v))
	var s Set
	s.PinHash(hex.EncodeToString(sum[:]))
	for _, e := range []string{`\n`, `\f`, `\u000a`, `\u0020`, `%0A`, `%20`} {
		text := "the old key:" + e + v + " was sent"
		want := "the old key:" + e + Marker + " was sent"
		if got := s.Hide(text); got != want {
			t.Errorf("Hide(%q) = %q, want %q", text, got, want)
		}
		doc := mustJSON(t, map[string]string{"output": text})
		if out, changed := s.HideJSON([]byte(doc), nil); !changed || strings.Contains(string(out), v) || !json.Valid(out) {
			t.Errorf("HideJSON(%s) = %s, want the key hidden in valid JSON", doc, out)
		}
	}
	for _, text := range []string{
		"sum%3D" + v + "0",
		`digest\u201c` + v + "0",
	} {
		if got := s.Hide(text); got != text {
			t.Errorf("changed:\n in  %q\n got %q", text, got)
		}
	}
}

// A value read from a credential header is remembered from MinCredential
// bytes, digits only or small letters included, and a value under MinKnown
// is hidden only as a whole word: never inside a longer run of letters and
// digits. Remember keeps its own rule: such values are ordinary text there.
func TestCredentialValuesShortAreHiddenAsWords(t *testing.T) {
	var s Set
	s.RememberCredential("48213977", "qzmvlrkxwp", "a-b_c.d9", "1234567", "short ws")
	s.RememberHeader("Bearer Fk3s9QzP2")
	s.Remember("00000000", "plainword")
	for in, want := range map[string]string{
		"sid 48213977.":          "sid " + Marker + ".",
		"sid=48213977;x":         "sid=" + Marker + ";x",
		"948213977 482139770":    "948213977 482139770",
		"tok qzmvlrkxwp":         "tok " + Marker,
		"qzmvlrkxwpq":            "qzmvlrkxwpq",
		"[a-b_c.d9]":             "[" + Marker + "]",
		"xa-b_c.d9":              "xa-b_c.d9",
		"auth Fk3s9QzP2":         "auth " + Marker,
		"1234567 is too short":   "1234567 is too short",
		"00000000 and plainword": "00000000 and plainword",
		`{"t":"tok qzmvlrkxwp"}`: `{"t":"tok ` + Marker + `"}`,
	} {
		if got := s.Hide(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if s.Knows("1234567") || s.Knows("short ws") || s.Knows("00000000") || s.Knows("plainword") {
		t.Fatal("a value under either rule was remembered")
	}
}

// A credential under MinCredential bytes is hidden only right after its
// name, in the shape it was sent in: name=value for a cookie or a query
// parameter, Header-Name: value for a header, any case, with blanks, quotes
// and a scheme word. Bare, in another shape or inside a longer name or word,
// it stays.
func TestShortCredentialHiddenOnlyBesideItsName(t *testing.T) {
	var s Set
	s.RememberPair("sid", '=', "7031")
	s.RememberPair("X-Auth-Token", ':', "ab12")
	s.RememberPair("Authorization", ':', "Bearer Zk9")
	s.RememberPair("lang", '=', "this is long")
	s.RememberPair("big", '=', "12345678")
	for in, want := range map[string]string{
		"Cookie: sid=7031; a=b":      "Cookie: sid=" + Marker + "; a=b",
		`SID = "7031"`:               `SID = "` + Marker + `"`,
		"?sid=7031&x=1":              "?sid=" + Marker + "&x=1",
		"x-auth-token: ab12":         "x-auth-token: " + Marker,
		"X-Auth-Token:'ab12'":        "X-Auth-Token:'" + Marker + "'",
		"authorization: Bearer Zk9.": "authorization: Bearer " + Marker + ".",
		"code 7031 ok":               "code 7031 ok",
		"xsid=7031":                  "xsid=7031",
		"my-sid=7031":                "my-sid=7031",
		"sid=70312":                  "sid=70312",
		"sid: 7031":                  "sid: 7031",
		"X-Auth-Token=ab12":          "X-Auth-Token=ab12",
		`{"sid":"7031"}`:             `{"sid":"7031"}`,
		"ab12 Zk9":                   "ab12 Zk9",
		"big=12345678":               "big=12345678",
	} {
		if got := s.Hide(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if s.Knows("7031") || s.Knows("ab12") {
		t.Fatal("a short value was remembered on its own")
	}
}

// A short value, alone or beside its name, is found after an escaped line
// break or tab, as a tool's quoted output writes them: the escape's letter
// must not read as part of the value's word.
func TestShortValuesAfterEscapedWhiteSpace(t *testing.T) {
	var s Set
	s.RememberCredential("48213977")
	s.RememberPair("sid", '=', "7031")
	for in, want := range map[string]string{
		`{"out":"a\n48213977"}`:     `{"out":"a\n` + Marker + `"}`,
		`{"out":"a\t48213977"}`:     `{"out":"a\t` + Marker + `"}`,
		`{"out":"a\u000a48213977"}`: `{"out":"a\u000a` + Marker + `"}`,
		`cookie\nsid=7031`:          `cookie\nsid=` + Marker,
		`a\x48213977`:               `a\x48213977`,
	} {
		if got := s.Hide(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// A number in JSON that is a known value is hidden as the string Marker,
// and the JSON stays valid, where any JSON goes (a nil rule, a Free key).
// A number inside a longer one, and one in a field the rule keeps as
// AgentBus's own or does not free, stays a number.
func TestKnownNumberInJSONHidden(t *testing.T) {
	var s Set
	s.RememberCredential("48213977")
	for _, c := range []struct {
		rule    *JSONRule
		in, out string
	}{
		{nil, `{"n":48213977,"m":748213977,"f":-1.5e3,"a":[48213977]}`,
			`{"n":"[hidden]","m":748213977,"f":-1.5e3,"a":["[hidden]"]}`},
		{nil, `48213977`, `"[hidden]"`},
		{&JSONRule{Own: map[string]bool{"seq": true}, Free: map[string]bool{"tool_input": true}},
			`{"seq":48213977,"latency_ms":48213977,"tool_input":{"sid":48213977},"data":48213977}`,
			`{"seq":48213977,"latency_ms":48213977,"tool_input":{"sid":"[hidden]"},"data":48213977}`},
		{&JSONRule{Free: map[string]bool{"data": true}}, `{"data":48213977}`, `{"data":"[hidden]"}`},
	} {
		got, changed := s.HideJSON([]byte(c.in), c.rule)
		if string(got) != c.out || changed != (c.in != c.out) || !json.Valid(got) {
			t.Errorf("HideJSON(%s) = %s, %v; want %s", c.in, got, changed, c.out)
		}
	}
}

// A short header credential after a scheme of any shape (digits,
// punctuation) is learned and matched by the one scheme rule (schemeSkip),
// so its echo beside its header name and scheme is hidden. Each case
// failed while matching read a scheme as letters only and learning did not.
func TestShortHeaderAfterAnySchemeIsHidden(t *testing.T) {
	for _, c := range []struct{ name, header, echo, want string }{
		{"X-Auth-Token", "Token2 abc123", "x-auth-token: Token2 abc123.", "x-auth-token: Token2 " + Marker + "."},
		{"X-Key", "X-1 v", "X-Key: X-1 v", "X-Key: X-1 " + Marker},
		{"Authorization", "Tok.en_v2 q9", `Authorization: "Tok.en_v2  q9"`, `Authorization: "Tok.en_v2  ` + Marker + `"`},
		{"Authorization", "Bearer Zk9", "authorization:\tBearer\tZk9", "authorization:\tBearer\t" + Marker},
		{"X-Auth-Token", "ab12", "X-Auth-Token: ab12", "X-Auth-Token: " + Marker},
	} {
		var s Set
		s.RememberPair(c.name, ':', c.header)
		if got := s.Hide(c.echo); got != c.want {
			t.Errorf("%s: %q learned, %q echoed: %q, want %q", c.name, c.header, c.echo, got, c.want)
		}
		// The bare value, and the scheme alone, stay.
		bare := afterScheme(c.header)
		if got := s.Hide("bare " + bare); got != "bare "+bare {
			t.Errorf("%s: bare %q hidden: %q", c.name, bare, got)
		}
	}
}

// An AgentBus key glued to other text is hidden whole in every process, one that
// never handled it too, and the text before it stays: after an underscore (#570), an
// escaped = or / (#828), the letter a colour code ends with (#345), or a word. A turn's
// token starts with the runner's id. Names and shorter ids of the same look stay
// as they are. Made up.
func TestHidesAnAgentBusKeyGluedToOtherText(t *testing.T) {
	var s Set
	sum := strings.Repeat("0123456789abcdef", 4)
	for _, key := range []string{"abp_" + sum, "abs_" + sum + sum, "abr_run_abcdefabcdefabcd.att_0123456789abcdef.1." + sum} {
		for _, before := range []string{"refused_", "key%3D", "key%2F", `key\u003d`, `key\u005f`, "\x1b[31m", "[31m", `\u001b[31m`, `\x1b[31m`, "key"} {
			if got, want := s.Hide(before+key+" here"), before+Marker+" here"; got != want {
				t.Errorf("Hide(%q) = %q, want %q", before+key+" here", got, want)
			}
		}
	}
	for _, text := range []string{"mean_abs_error_v2_of_the_model", "tabs_0123456789abcdef", "labs_run_the_nightly_checks", "grabs_" + sum[:40]} {
		if got := s.Hide(text); got != text {
			t.Errorf("Hide(%q) = %q", text, got)
		}
	}
}

// A name in code that starts as an AgentBus key does is no key, and stays, and so
// does a turn's token that was cut before its attempt: a runner's id is no secret.
// Any other key that was cut is still hidden. Made up.
func TestANameInCodeIsNoAgentBusKey(t *testing.T) {
	var s Set
	sum := strings.Repeat("0123456789abcdef", 4)
	for _, text := range []string{"rel = abs_path.relative_to(root)", "abs_path.parent.mkdir(parents=True)",
		"if not abs_target.startswith(abs_directory):", "abs_position_embedding_type", "abr_run_" + sum[:16]} {
		if got := s.Hide(text); got != text {
			t.Errorf("Hide(%q) = %q", text, got)
		}
	}
	for _, key := range []string{"abp_" + sum, "abp_" + sum[:16], "abs_abcdef" + sum[:12], "abr_run_" + sum[:16] + ".t_"} {
		if got := s.Hide("key " + key + " here"); got != "key "+Marker+" here" {
			t.Errorf("Hide(%q) = %q, want it hidden", key, got)
		}
	}
}
