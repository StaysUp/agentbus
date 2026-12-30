package run

import (
	"io"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/redact"
)

// An agent's error tail keeps its last lines, bounded, as text, with what
// looks like a secret hidden; the reason a turn failed stays readable.
func TestErrorTail(t *testing.T) {
	var b strings.Builder
	for i := range 40 {
		b.WriteString("line ")
		b.WriteString(strings.Repeat("x", i))
		b.WriteString("\n")
	}
	b.WriteString("\x1b[31mError: Eligibility check failed: request failed with status 401\x1b[0m\n\n")
	b.WriteString("auth: Bearer abcdefghijklmnop.qrstuvwx and api_key=sk-live-0123 and token: \"tok_99\"\n")
	b.WriteString("key sk-ant-api03-AbCdEf0123456789AbCdEf0123456789xyz and the turn's abtok_0123456789\n")
	got := errorTail([]byte(b.String()), false, "abtok_0123456789")
	lines := strings.Split(got, "\n")
	if len(lines) > ErrorTailLines || len(got) > ErrorTailMax {
		t.Fatalf("%d lines, %d bytes", len(lines), len(got))
	}
	if !strings.Contains(got, "Error: Eligibility check failed: request failed with status 401") || strings.Contains(got, "\x1b") {
		t.Fatalf("the reason is not kept as text:\n%s", got)
	}
	for _, s := range []string{"abcdefghijklmnop", "sk-live-0123", "tok_99", "AbCdEf0123456789", "abtok_0123456789"} {
		if strings.Contains(got, s) {
			t.Errorf("%q is in the tail:\n%s", s, got)
		}
	}
	// api_key= hides the rest of the text.
	if last := lines[len(lines)-1]; last != "auth: Bearer [hidden] and api_key=[hidden]" {
		t.Errorf("last line %q", last)
	}
	// A long line is cut from its start, at a character.
	long := strings.Repeat("é", ErrorTailMax)
	if got := errorTail([]byte(long), false); len(got) > ErrorTailMax || !strings.HasSuffix(got, "é") || strings.ContainsRune(got, '�') {
		t.Fatalf("a long line: %d bytes", len(got))
	}
	if errorTail(nil, false) != "" || errorTail([]byte("\n \n"), false) != "" {
		t.Fatal("nothing written is no tail")
	}
	if v := secretValues([]string{"OPENROUTER_API_KEY=sk-or-123456", "PATH=/bin", "AGENTBUS_TOKEN=abc"}); len(v) != 1 || v[0] != "sk-or-123456" {
		t.Fatalf("secret values %q", v)
	}
}

// A tail whose start was cut (the buffer kept its last bytes) drops its
// first line: it may start inside a secret, past the part that names it,
// so neither hide nor the shapes would catch it (0.5.1).
func TestErrorTailCutDropsFirstLine(t *testing.T) {
	// The cut fell inside "api_key=sk-or-v1-a1b2...": only "b2c3d4" is left.
	b := []byte("b2c3d4\nError: request failed with status 401\n")
	got := errorTail(b, true, "sk-or-v1-a1b2c3d4")
	if strings.Contains(got, "b2c3d4") || got != "Error: request failed with status 401" {
		t.Fatalf("cut tail %q", got)
	}
	if got := errorTail(b, false); !strings.Contains(got, "b2c3d4") {
		t.Fatalf("uncut tail lost its first line: %q", got)
	}
	if got := errorTail([]byte("one long cut line, all of it maybe a secret"), true); got != "" {
		t.Fatalf("one cut line kept: %q", got)
	}
}

// A failed agent's reason is its error line from all of its kept stderr,
// with secrets hidden, even when a list after it pushed it out of the tail
// (agy 1.5.9's unknown --model, 2026-11-14), else its exit code.
func TestErrorReason(t *testing.T) {
	b := `error: invalid model selection (--model "x"): model x is not recognized, key sk-ant-api03-AbCdEf0123456789AbCdEf0123456789xyz` + "\nAvailable models:\n"
	for i := range 25 {
		b += "  Gemini " + strings.Repeat("9", i%3+1) + " Flash (Low)\n"
	}
	if tail := errorTail([]byte(b), false); strings.Contains(tail, "invalid model") {
		t.Fatalf("the tail still holds the error line; the test needs a longer list:\n%s", tail)
	}
	got, _ := errorReason([]byte(b), false, 1)
	if !strings.HasPrefix(got, `error: invalid model selection (--model "x")`) || strings.Contains(got, "AbCdEf0123456789") {
		t.Fatalf("reason %q", got)
	}
	if got, _ := errorReason([]byte("  Gemini 3.1 Pro (Low)\n"), false, 2); got != "the agent exited with code 2 and wrote no reason to its error output" {
		t.Fatalf("a list only: %q", got)
	}
	if got, _ := errorReason([]byte("b2c3d4 secret rest\nError: boom\n"), true, 1, "sk-or-v1-a1b2c3d4"); got != "Error: boom" {
		t.Fatalf("cut: %q", got)
	}
}

// A secret named secret_key or private_key, one given to a --password or
// --token flag with a space, and the password in a scheme://user:pass@host
// URL are hidden too; a port after a host and a plain word after "token"
// are not.
func TestErrorTailHidesNamedFlagAndURLSecrets(t *testing.T) {
	for _, c := range []struct{ line, want string }{
		{"Error: aws_secret_key = wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "Error: aws_secret_key = [hidden]"},
		{"Error: private_key: hunter2hunter2", "Error: private_key: [hidden]"},
		{"Error: mysql --password S3cretPassw0rd failed", "Error: mysql --password [hidden]"},
		{"Error: login -token tok_0123456789 refused", "Error: login -token [hidden]"},
		{"Error: connect postgres://admin:S3cretPassw0rd@db:5432/app refused", "Error: connect postgres://admin:[hidden]@db:5432/app refused"},
		{"Error: GET https://api.example.com:8443/v1/models failed", "Error: GET https://api.example.com:8443/v1/models failed"},
		{"Error: the token expired", "Error: the token expired"},
	} {
		if got := errorTail([]byte(c.line), false); got != c.want {
			t.Errorf("errorTail(%q)\n got %q\nwant %q", c.line, got, c.want)
		}
	}
}

// A failed command printed as a list of quoted arguments, on stderr: the value
// after a secret flag never reaches run.ended's error_tail (#631).
func TestErrorTailHidesAFlagsValueInAQuotedCommand(t *testing.T) {
	in := "Traceback (most recent call last):\n" +
		"subprocess.CalledProcessError: Command '['mysql', '--password', 'FAKEvalue']' returned non-zero exit status 1.\n"
	want := "Traceback (most recent call last):\n" +
		"subprocess.CalledProcessError: Command '['mysql', '--password', [hidden]"
	if got := errorTail([]byte(in), false); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// A secret name hides the rest of its line, quotes and all; an @ in a
// URL's query or fragment is not taken for the end of a password; and a flag
// whose value is a name and its separator hides both, leaving nothing for no
// rule to catch.
func TestErrorTailHidesQuotedSecretsAndStopsURLAtQuery(t *testing.T) {
	for _, c := range []struct{ line, want string }{
		// Quoted values.
		{`Error: run --password "hunter2" failed`, `Error: run --password [hidden]`},
		{`Error: private_key: "correct horse battery" bad`, `Error: private_key: [hidden]`},
		{`Error: password='one two' end`, `Error: password=[hidden]`},
		{`Error: password: "abcdef ghi`, `Error: password: [hidden]`},
		// An @ after a ? or # is not a password's end.
		{`Error: GET https://host:8443?x=a@b failed`, `Error: GET https://host:8443?x=a@b failed`},
		{`Error: GET https://host:8443#a@b failed`, `Error: GET https://host:8443#a@b failed`},
		{`Error: GET https://user:s3cret@host/p?x=a@b failed`, `Error: GET https://user:[hidden]@host/p?x=a@b failed`},
		// A URL with no user name, as Redis writes its password.
		{`Error: connect redis://:hunter2@cache:6379 refused`, `Error: connect redis://:[hidden]@cache:6379 refused`},
		// A flag whose value is a name and its separator.
		{`Error: login -token password: abcdef1 refused`, `Error: login -token [hidden]`},
		// Still unchanged.
		{`Error: the token expired`, `Error: the token expired`},
	} {
		if got := errorTail([]byte(c.line), false); got != c.want {
			t.Errorf("errorTail(%q)\n got %q\nwant %q", c.line, got, c.want)
		}
	}
}

// r2#11: a credential AgentBus handled is hidden before an error is cut, so
// no part of it is kept, though it has no shape and no name says it is one.
// Made up.
func TestErrorKnownBeforeCut(t *testing.T) {
	const key = "FAKEopaque0123456789abcdef"
	redact.Known.Remember(key)
	b := []byte("Error: " + strings.Repeat("x ", 140) + key + "\n")
	for _, got := range []string{line(errorReason(b, false, 1)), errorTail(b, false)} {
		if strings.Contains(got, "FAKEopaque") || strings.Contains(got, "6789abcdef") {
			t.Fatalf("kept part of the key: %q", got)
		}
	}
}

// Hashes, ids, a blockchain address and a transaction signature in error
// output stay whole: only credentials are hidden.
func TestErrorTailKeepsHashesAndSignatures(t *testing.T) {
	for _, l := range []string{
		"Error: checkpoint e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855 missing",
		"Error: commit 35840a5f0c3e8b1d2a4f6e7c9b0a1d2e3f4a5b6c not found",
		"Error: transfer to 0xdAC17F958D2ee523a2206206994597C13D831ec7 failed",
		"Error: account TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA closed",
		"Error: signature 5VERv8NMvzbJMEkV8xnrLkEaWRtSz9CosKDYjCJjBRnbJLgp8uirBgmQpjKhoR4tjF3ZpRzrFmBV6UjKdiSZkQUW not confirmed",
	} {
		if got := errorTail([]byte(l), false); got != l {
			t.Errorf("changed:\n in  %q\n got %q", l, got)
		}
	}
}

// CodeRabbit (round 4): a person's name in GIT_AUTHOR_NAME is not a secret
// value, so it is never remembered and hidden in the record.
func TestSecretValuesSkipPlainNames(t *testing.T) {
	got := secretValues([]string{"GIT_AUTHOR_NAME=Ada Lovelace-Byron", "SSH_AUTH_SOCK=/tmp/agent.sock0123", "OPENAI_API_KEY=FAKEkey0123456789"})
	if len(got) != 1 || got[0] != "FAKEkey0123456789" {
		t.Fatalf("secretValues = %q", got)
	}
}

// Codex round 4, #4: a label and its value on the next line are seen together
// before the tail keeps the last lines, which drops the label. Made up.
func TestErrorTailLabelOnTheLineBefore(t *testing.T) {
	b := []byte("Error: api_key:\nFAKEmultiline0123456789\n" + strings.Repeat("detail\n", 19))
	for _, got := range []string{errorTail(b, false), line(errorReason(b, false, 1))} {
		if strings.Contains(got, "FAKEmultiline") {
			t.Fatalf("kept the key: %q", got)
		}
	}
}

// Codex round 5, #2, in error output: a known value that starts a longer key
// leaves the key's shape whole to find. Made up.
func TestErrorTailKnownPrefixOfALongerKey(t *testing.T) {
	redact.Known.Remember("sk-proj-FAKEtailPrefix0123456789")
	got := errorTail([]byte("Error: refused sk-proj-FAKEtailPrefix0123456789FAKEsuffix0123456789\n"), false)
	if strings.Contains(got, "FAKEsuffix") {
		t.Fatalf("kept part of the key: %q", got)
	}
}

// The error a harness wrote on its stdout's error end becomes the turn's
// error: the last one the output held, a last line without a newline too,
// cleaned of control characters and secrets, one line, bounded.
func TestResultReason(t *testing.T) {
	claude, _ := harness.Get("claude")
	s := &idScanner{harness: claude}
	io.WriteString(s, `{"type":"assistant"}`+"\n"+
		`{"type":"result","is_error":true,"result":"Failed to authenticate: OAuth token has expired. Run `+"`claude auth login`"+`","session_id":"61f68158-eab5-46b8-ae9c-3417fb19b695"}`)
	if got, _ := resultReason(s.Failed()); got != "Failed to authenticate: OAuth token has expired. Run `claude auth login`" {
		t.Fatalf("claude's error end: %q", got)
	}
	if s.ID() != "61f68158-eab5-46b8-ae9c-3417fb19b695" {
		t.Fatalf("the session id after Failed: %q", s.ID())
	}
	// A normal end leaves none.
	ok := &idScanner{harness: claude}
	io.WriteString(ok, `{"type":"result","is_error":false,"result":"done"}`+"\n")
	if line, whole := resultReason(ok.Failed()); ok.Failed() != "" || line != "" || whole != "" {
		t.Fatalf("a normal end: %q", ok.Failed())
	}
	// Many lines, a colour code, a key the turn handled and one shaped like
	// a key, and a length past the bound: one clean line, cut at a space.
	text := "\x1b[31mrequest failed\x1b[0m with key sk-live-ab12cd34ef56 and tok_handled_42\nsecond line\n" + strings.Repeat("word ", 200)
	got, whole := resultReason(text, "tok_handled_42")
	if strings.ContainsAny(got, "\n\x1b") || strings.Contains(got, "sk-live-ab12cd34ef56") || strings.Contains(got, "tok_handled_42") ||
		!strings.HasPrefix(got, "request failed with key [hidden]") || len(got) > event.ErrorLineMax {
		t.Fatalf("cleaned: %q", got)
	}
	if !strings.HasSuffix(whole, strings.Repeat("word ", 199)+"word") || strings.Contains(whole, "sk-live-ab12cd34ef56") || strings.Contains(whole, "tok_handled_42") || strings.Contains(whole, "\x1b") {
		t.Fatalf("whole: %q", whole)
	}
	long, _ := resultReason(strings.Repeat("word ", 200))
	if len(long) > event.ErrorLineMax || !strings.HasSuffix(long, "…") {
		t.Fatalf("bounded: %d %q", len(long), long)
	}
}

// A child that printed a private key (a key file it could not parse) and
// was cut to its last bytes inside the key leaves its last body lines and
// its END line: they are hidden, and the reason after them stays. Made up.
func TestErrorTailCutInsideAPrivateKey(t *testing.T) {
	b := []byte("lMcy5hbW9udGgFAKEcut\n" +
		"MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQFAKEbody01234\n" +
		"FAKEtail0123==\n" +
		"-----END RSA PRIVATE KEY-----\n" +
		"Error: the key could not be read\n")
	got := errorTail(b, true)
	for _, s := range []string{"FAKEbody01234", "FAKEtail0123", "FAKEcut"} {
		if strings.Contains(got, s) {
			t.Errorf("%q is in the tail:\n%s", s, got)
		}
	}
	if !strings.HasSuffix(got, "\nError: the key could not be read") {
		t.Errorf("the reason is not kept:\n%s", got)
	}
	if got, _ := errorReason(b, true, 1); got != "Error: the key could not be read" {
		t.Errorf("reason %q", got)
	}
	// CodeRabbit on #229: body lines may end in spaces or tabs (RFC 7468).
	b = []byte("lMcy5hbW9udGgFAKEcut\n" +
		"MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQFAKEbody01234 \t\n" +
		"FAKEtail0123==  \n" +
		"-----END RSA PRIVATE KEY-----\n" +
		"Error: the key could not be read\n")
	got = errorTail(b, true)
	if strings.Contains(got, "FAKEbody01234") || strings.Contains(got, "FAKEtail0123") || !strings.HasSuffix(got, "\nError: the key could not be read") {
		t.Errorf("body lines ending in white space:\n%s", got)
	}
}

// A child that printed a key cut before its END line, and its reason after
// it, leaves none of the key: the key runs to the end of the text, so the
// reason is hidden with it (sushant-me on #229). Made up.
func TestErrorTailPrivateKeyCutBeforeItsEnd(t *testing.T) {
	b := []byte("junk\n" +
		"-----BEGIN PGP PRIVATE KEY BLOCK-----\n" +
		"Version:GnuPG\n" +
		"\n" +
		"MIIEvQIBADANBgkqhkiG9w0BAQEFAASCFAKEbody01234\n" +
		"could not parse the key\n")
	if got := errorTail(b, true); got != redact.Marker {
		t.Errorf("tail %q", got)
	}
	if got, _ := errorReason(b, true, 1); got != redact.Marker {
		t.Errorf("reason %q", got)
	}
}

func line(why string, _ bool) string { return why }

// An agent's own line is said to be, and its exit code, which AgentBus words, is not.
func TestErrorReasonSaysWhoseItIs(t *testing.T) {
	for b, want := range map[string]bool{"Error: boom\n": true, "": false} {
		if why, said := errorReason([]byte(b), false, 1); said != want {
			t.Errorf("%q is the agent's: %v, want %v", why, said, want)
		}
	}
}

// The line our words replace is the tail's last, once, and the tail keeps its bounds.
func TestTailWithKeepsTheLineWithinItsBounds(t *testing.T) {
	for _, c := range [][3]string{{"", "why", "why"}, {"a\nb", "why", "a\nb\nwhy"}, {"a\nwhy\nb", "why", "a\nwhy\nb"}} {
		if got := tailWith(c[0], c[1]); got != c[2] {
			t.Errorf("tailWith(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
	got := tailWith(strings.Repeat("x\n", ErrorTailLines), "why")
	if n := len(strings.Split(got, "\n")); n > ErrorTailLines || !strings.HasSuffix(got, "\nwhy") {
		t.Errorf("a full tail: %d lines, %q", n, got)
	}
	if got := tailWith(strings.Repeat("y", ErrorTailMax), "why"); len(got) > ErrorTailMax || !strings.HasSuffix(got, "why") {
		t.Errorf("a long tail: %d bytes", len(got))
	}
}

// A colour code around a secret or its name leaves no letters behind that
// keep the secret's shape from being seen. A coloured logger writes
// "token\x1b[0m=" and a coloured line can start right at a key. Made up.
func TestErrorTailHidesSecretsInColour(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[31mERRO\x1b[0m auth failed \x1b[36mtoken\x1b[0m=FAKEfake0123456789abc":               "ERRO auth failed token=[hidden]",
		"error: bad credentials \x1b[1mghp_FAKEfake0123456789FAKEfake0123\x1b[0m":                  "error: bad credentials [hidden]",
		"\x1b[1;31mrefused\x1b[m key \x1b[38;5;208msk-ant-api03-FAKEfake0123456789FAKEfake\x1b[0m": "refused key [hidden]",
		// What the rest of a code ended or split was found before, and is
		// still: a word boundary its "~" or "[" made, a URL's user.
		"bad\x1b[1~ghp_FAKEfake0123456789FAKEfake0123":            "bad[hidden]",
		"refused AKIAFAKEFAKEFAKE1234\x1b[0mfailed":               "refused [hidden]failed",
		"get https://us\x1b[1~er:FAKEpass0123@example.com failed": "get https://user:[hidden]@example.com failed",
		// A key a code splits is found whole.
		"error: ghp_FAKE\x1b[1~fake0123456789FAKEfake0123": "error: [hidden]",
	} {
		if got := errorTail([]byte(in+"\n"), false); got != want {
			t.Errorf("errorTail(%q) = %q, want %q", in, got, want)
		}
		if got, _ := errorReason([]byte(in+"\n"), false, 1); got != want {
			t.Errorf("errorReason(%q) = %q, want %q", in, got, want)
		}
	}
}

// Every kind of terminal control sequence is removed whole, not only colour
// codes, and a secret next to one is hidden as it is without it: what is
// left of a window title, a link or tput sgr0's reset no longer sits against
// a key or between a name and its "=" (#355). Made up.
func TestErrorTailHidesSecretsNextToAnyControl(t *testing.T) {
	for in, want := range map[string]string{
		// #355: a window title ended by BEL, a charset sequence.
		"\x1b]0;title\x07ghp_FAKEfake0123456789FAKEfake0123": "[hidden]",
		"\x1b(Bghp_FAKEfake0123456789FAKEfake0123":           "[hidden]",
		// tput sgr0 on xterm is "\x1b(B\x1b[m" (mikebillnova-create on #346).
		"auth failed \x1b[36mtoken\x1b(B\x1b[m=FAKEfake0123456789abc": "auth failed token=[hidden]",
		// A link (OSC 8) ended by ST; a title with ST.
		"see \x1b]8;;https://example.com\x1b\\ghp_FAKEfake0123456789FAKEfake0123\x1b]8;;\x1b\\ now": "see [hidden] now",
		"\x1b]2;my title\x1b\\sk-ant-api03-FAKEfake0123456789FAKEfake":                              "[hidden]",
		// Cursor save and restore, a reverse index, an 8-bit CSI and OSC, a DCS.
		"progress \x1b7\x1b8ghp_FAKEfake0123456789FAKEfake0123":      "progress [hidden]",
		"x \x1bMghp_FAKEfake0123456789FAKEfake0123":                  "x [hidden]",
		"token\u009b0m=FAKEfake0123456789abc":                        "token=[hidden]",
		"Error: \u009d0;agent\x07ghp_FAKEfake0123456789FAKEfake0123": "Error: [hidden]",
		"x \x1bP1$r0m\x1b\\ghp_FAKEfake0123456789FAKEfake0123":       "x [hidden]",
		"Error:\x1b]0;agent\u009c disk full":                         "Error: disk full",
		// A word straight against a key once the sequence is gone.
		"bad\x1b(Bghp_FAKEfake0123456789FAKEfake0123":                 "bad[hidden]",
		"error: \x1b[31mbad\x1b[0mghp_FAKEfake0123456789FAKEfake0123": "error: bad[hidden]",
		// What only the rest of a sequence ended is still found: a key
		// that would run into the word after it (SerhiiKorniichuk1 on #346).
		"AKIA\x1b[1;31m7YKNCJM2QC55UW6C\x1b]8;;\x07\x1bM": "[hidden]",
		"\x1b[0mAKIAJRB25HMN5ELJAPT7\x1b]8;;\x1b\\done-":  "[hidden]done-",
		"/AKIAU5FHK\x1b[mT5Y3U3FPJDV\x1b(B\x1b[mbadbad":   "/[hidden]badbad",
		// A string left open takes only its introducer, not the line.
		"Error: \x1b]0;title disk full": "Error: 0;title disk full",
		"Error: \x1bPq#1 disk full":     "Error: q#1 disk full",
	} {
		if got := errorTail([]byte(in+"\n"), false); got != want {
			t.Errorf("errorTail(%q) = %q, want %q", in, got, want)
		}
		if got, _ := errorReason([]byte(in+"\n"), false, 1); got != want {
			t.Errorf("errorReason(%q) = %q, want %q", in, got, want)
		}
	}
}

// cleanText takes bytes that are not UTF-8 one at a time, as they are
// (mikebillnova-create on #346).
func TestCleanTextKeepsBytesThatAreNotUTF8(t *testing.T) {
	for _, s := range []string{"x\xff", "a\xffbcd", "\xff\x1b[0m\xfe"} {
		want := strings.ReplaceAll(s, "\x1b[0m", "")
		if got := cleanText(s); got != want {
			t.Errorf("cleanText(%q) = %q, want %q", s, got, want)
		}
	}
}

// An 8-bit control string left open ends at the next 8-bit control, as
// ECMA-48 allows none in its body: it takes only its introducer, and the
// next sequence is read on its own. Each unended string was read to its
// line's end, so a text of them cost its length squared.
func TestAnOpenControlStringEndsAtTheNextC1(t *testing.T) {
	for _, c := range [][2]string{
		{"0;title\u009b31m done\u009c", ""},
		{"0;title\u0090q\x07", ""},
		{"0;title\u009c", "0;title\u009c"},
	} {
		if n := stringEnd(c[0], true); c[0][:n] != c[1] {
			t.Errorf("stringEnd(%q) = %d", c[0], n)
		}
	}
	in := "Error: \u009d0;agent \u009b1mghp_FAKEfake0123456789FAKEfake0123\u009b0m"
	if got := errorTail([]byte(in+"\n"), false); got != "Error: 0;agent [hidden]" {
		t.Errorf("errorTail(%q) = %q", in, got)
	}
}

// A raw 8-bit control, one byte that is not UTF-8, is read as the C1 control it
// is before the text is made UTF-8: "token\x9b0m=" is a coloured "token=", not
// "token\uFFFD0m=", whose value no rule found. Made up.
func TestErrorTailReadsARawEightBitControl(t *testing.T) {
	for in, want := range map[string]string{
		"token\x9b0m=FAKEvalue0123":                                "token=[hidden]",
		"Error: \x9d0;title\x07ghp_FAKEfake0123456789FAKEfake0123": "Error: [hidden]",
		// A byte that is no control stays the replacement character.
		"bad \xff byte": "bad \uFFFD byte",
	} {
		if got := errorTail([]byte(in+"\n"), false); got != want {
			t.Errorf("errorTail(%q) = %q, want %q", in, got, want)
		}
	}
}

// Two codes around and inside a key, neither of which leaves a border once
// it is removed: every reading of the text missed it (review of #345's fix).
// One reading with its seams finds it. Made up.
func TestErrorTailHidesAKeyBetweenTwoCodes(t *testing.T) {
	for in, want := range map[string]string{
		"AKIA\x1b[31mFAKEFAKEFAKE1234\x1b[0msuffix":                 "[hidden]suffix",
		"x\x1b[1mghp_FAKEfake\x1b[0m0123456789FAKEfake0123\x1b[0mz": "x[hidden]",
		"bad\x1b[36msk-ant-api03-FAKEfake0123\x07":                  "bad[hidden]",
	} {
		if got := errorTail([]byte(in+"\n"), false); got != want {
			t.Errorf("errorTail(%q) = %q, want %q", in, got, want)
		}
	}
}

// What a text with no control code gives is redact.ErrorText's, its marks
// too: a part of a JSON number hides the whole number, as a quoted Marker
// (review: cleanText marked the bytes it found and gave
// {"count":[hidden]90[hidden]90}).
func TestCleanTextIsErrorTextWithNoCode(t *testing.T) {
	hide := []string{"12345678"}
	for _, s := range []string{
		`{"count":12345678901234567890}`,
		`{"a":[1,12345678,3],"b":"x 12345678 y"}`,
		"password: FAKEvalue\nnext line",
		`Command '['mysql', '--password', 'FAKEvalue']' failed`,
		"Bearer s3cr3t was refused",
		"plain words, ghp_FAKEfake0123456789FAKEfake0123, more",
		"",
	} {
		if got, want := cleanText(s, hide...), redact.ErrorText(s, hide...); got != want {
			t.Errorf("cleanText(%q) = %q, ErrorText %q", s, got, want)
		}
	}
}
