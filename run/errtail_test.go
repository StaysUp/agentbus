package run

import (
	"io"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/redact"
)

// An agent's error tail keeps its last lines, bounded, as text, with each
// credential the turn handled hidden; the reason a turn failed stays readable.
func TestErrorTail(t *testing.T) {
	var b strings.Builder
	for i := range 40 {
		b.WriteString("line ")
		b.WriteString(strings.Repeat("x", i))
		b.WriteString("\n")
	}
	b.WriteString("\x1b[31mError: Eligibility check failed: request failed with status 401\x1b[0m\n\n")
	b.WriteString("the turn's abtok_0123456789, not --token FAKEprinted\n")
	got := errorTail([]byte(b.String()), false, "abtok_0123456789")
	lines := strings.Split(got, "\n")
	if len(lines) > ErrorTailLines || len(got) > ErrorTailMax {
		t.Fatalf("%d lines, %d bytes", len(lines), len(got))
	}
	if !strings.Contains(got, "Error: Eligibility check failed: request failed with status 401") || strings.Contains(got, "\x1b") {
		t.Fatalf("the reason is not kept as text:\n%s", got)
	}
	// What the agent printed itself stays as it printed it.
	if last := lines[len(lines)-1]; last != "the turn's [hidden], not --token FAKEprinted" {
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
// first line: it may start inside a secret, so its rest equals no
// value of hide (0.5.1).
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
	b := `error: invalid model selection (--model "x"): model x is not recognized, key FAKEreason0123` + "\nAvailable models:\n"
	for i := range 25 {
		b += "  Gemini " + strings.Repeat("9", i%3+1) + " Flash (Low)\n"
	}
	if tail := errorTail([]byte(b), false); strings.Contains(tail, "invalid model") {
		t.Fatalf("the tail still holds the error line; the test needs a longer list:\n%s", tail)
	}
	got, _ := errorReason([]byte(b), false, 1, "FAKEreason0123")
	if !strings.HasPrefix(got, `error: invalid model selection (--model "x")`) || strings.Contains(got, "FAKEreason") {
		t.Fatalf("reason %q", got)
	}
	if got, _ := errorReason([]byte("  Gemini 3.1 Pro (Low)\n"), false, 2); got != "the agent exited with code 2 and wrote no reason to its error output" {
		t.Fatalf("a list only: %q", got)
	}
	if got, _ := errorReason([]byte("b2c3d4 secret rest\nError: boom\n"), true, 1, "sk-or-v1-a1b2c3d4"); got != "Error: boom" {
		t.Fatalf("cut: %q", got)
	}
}

// Colour codes are taken out whole, so they do not hide which line is the
// error: an error line in colour is found behind a warning, and a line of
// nothing but codes is no reason.
func TestErrorReasonInColour(t *testing.T) {
	for _, tc := range []struct{ in, why, tail string }{
		{"\x1b[93m\x1b[1m!\x1b[0m retrying\n\x1b[91m\x1b[1mError: \x1b[0mmodel x not found\n",
			"Error: model x not found", "! retrying\nError: model x not found"},
		{"\x1b[0m\nmodel x not found\n", "model x not found", "model x not found"},
		{"\x1b[2K\x1b[1G\x1b[38;5;196mfatal\x1b[m: no model\n", "fatal: no model", "fatal: no model"},
		// No escape character: the agent's own text, kept as it is.
		{"Error: bad range [0m, 5m]\n", "Error: bad range [0m, 5m]", "Error: bad range [0m, 5m]"},
	} {
		if got := line(errorReason([]byte(tc.in), false, 1)); got != tc.why {
			t.Errorf("reason of %q: %q, want %q", tc.in, got, tc.why)
		}
		if got := errorTail([]byte(tc.in), false); got != tc.tail {
			t.Errorf("tail of %q: %q, want %q", tc.in, got, tc.tail)
		}
	}
}

// A key is hidden with a colour code before, after or inside it. Made up.
func TestErrorTailHidesAKeyInColour(t *testing.T) {
	const key, own = "FAKEcolour0123456789abcdef", "abq_FAKEcolour0123456789"
	for in, want := range map[string]string{
		"bad \x1b[1m" + key + "\x1b[0m":          "bad [hidden]",
		"bad " + key[:10] + "\x1b[1m" + key[10:]: "bad [hidden]",
		"bad " + key[:10] + "\x1b" + key[10:]:    "bad [hidden]",
		"bad\x1b[1~" + own + " here":             "bad[hidden] here",
	} {
		if got := errorTail([]byte(in), false, key); got != want {
			t.Errorf("errorTail(%q) = %q, want %q", in, got, want)
		}
	}
}

// r2#11: a credential AgentBus handled is hidden before an error is cut, so
// no part of it is kept.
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
	// Many lines, a colour code, a key the turn handled, and a length past the bound: one clean line, cut at a space.
	text := "\x1b[31mrequest failed\x1b[0m with key tok_handled_42\nsecond line\n" + strings.Repeat("word ", 200)
	got, whole := resultReason(text, "tok_handled_42")
	if strings.ContainsAny(got, "\n\x1b") || strings.Contains(got, "tok_handled_42") ||
		!strings.HasPrefix(got, "[31mrequest failed") && !strings.HasPrefix(got, "request failed") || len(got) > event.ErrorLineMax {
		t.Fatalf("cleaned: %q", got)
	}
	if !strings.HasSuffix(whole, strings.Repeat("word ", 199)+"word") || strings.Contains(whole, "tok_handled_42") || strings.Contains(whole, "\x1b") {
		t.Fatalf("whole: %q", whole)
	}
	long, _ := resultReason(strings.Repeat("word ", 200))
	if len(long) > event.ErrorLineMax || !strings.HasSuffix(long, "…") {
		t.Fatalf("bounded: %d %q", len(long), long)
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

// Credentials stay completely hidden when terminal formatting is removed.
func TestErrorTailRedactsWholeFormattedCredential(t *testing.T) {
	own := "abq_" + strings.Repeat("ab", 32)

	raw := "synthetic\x1b[2Kprivatevalue"
	for _, tc := range []struct {
		name string
		in   string
		hide []string
		want string
	}{
		{"formatted own", "bad " + own[:24] + "\x1b[0m" + own[24:], nil, "bad [hidden]"},
		{"isolated escape", "bad " + own[:24] + "\x1b" + own[24:], nil, "bad [hidden]"},
		{"explicit exact value", "bad " + own[:24] + "\x1b[0m" + own[24:], []string{own}, "bad [hidden]"},
		{"raw exact value", "bad " + raw, []string{raw}, "bad [hidden]"},
		{"adjacent formatting", "bad\x1b[1m" + own + "\x1b[0m here", nil, "bad[hidden] here"},
		{"literal brackets", "bad [0m, 5m]", nil, "bad [0m, 5m]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := errorTail([]byte(tc.in), false, tc.hide...); got != tc.want {
				t.Error("sanitised stderr did not match the expected output")
			}
			if got := line(errorReason([]byte(tc.in), false, 1, tc.hide...)); got != tc.want {
				t.Error("sanitised failure reason did not match the expected output")
			}
		})
	}
}
