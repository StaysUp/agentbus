package redact

import "testing"

// Wherever a bound cuts a text that holds a private key, at its start (a
// tail of stderr) or at its end (an error's bound), nothing of the key is
// left: what remains is the text around the key and one Marker. This holds
// the rule stated in SECURITY.md, that a key cut before its END is hidden to
// the end of the text and one whose BEGIN was cut from the start, for every
// cut, not only the listed cases. The two keys hold every body shape earlier
// reviews found leaking (#229): armor headers with and without a value, a
// Comment with punctuation, lines ending in white space, an error line
// inside the body, short lines, JSON escapes with \/ and \\n.
func TestPrivateKeyHiddenWhereverCut(t *testing.T) {
	for _, c := range []struct{ before, begin, body, end, after string }{
		{"gpg: cannot import: ", "-----BEGIN PGP PRIVATE KEY BLOCK-----",
			"\nVersion:GnuPG v2\nComment:\nComment: <ops@example.com> (laptop)\n\nlQOYBFAKEbody0123456789abcdef \t\nFAKEb01\nFAKEb02\nthe key could not be read\nFAKEtail0123==\n=FAKE\n",
			"-----END PGP PRIVATE KEY BLOCK-----", "\nError: could not load the key"},
		{`{"error":"cannot parse \"`, "-----BEGIN RSA PRIVATE KEY-----",
			`\\nProc-Type: 4,ENCRYPTED\\nDEK-Info:AES-128-CBC,FAKEiv01\\n\\nMIIEFAKEbody\/REVGFAKEleak0123\/x+  \\nFAKEb03\\n`,
			"-----END RSA PRIVATE KEY-----", `\\n\" here"}`},
	} {
		s := c.before + c.begin + c.body + c.end + c.after
		b0 := len(c.before)     // where the BEGIN line starts
		b1 := b0 + len(c.begin) // where it ends
		e0 := b1 + len(c.body)  // where the END line starts
		e1 := e0 + len(c.end)   // where it ends
		check := func(in, want string) {
			t.Helper()
			if got := String(in); got != want {
				t.Errorf("in   %q\n got  %q\n want %q", in, got, want)
			} else if again := String(got); again != got {
				t.Errorf("a second pass changed %q to %q", got, again)
			}
		}
		for i := 0; i <= len(s); i++ {
			// Its start cut at i.
			switch {
			case i <= b0: // the BEGIN line is whole
				check(s[i:], c.before[i:]+Marker+c.after)
			case i <= e0: // the END line is whole, the BEGIN line is not
				check(s[i:], Marker+c.after)
			default: // only a part of the END line is left, or none
				check(s[i:], s[i:])
			}
			// Its end cut at i.
			switch {
			case i < b1: // only a part of the BEGIN line is left, or none
				check(s[:i], s[:i])
			case i < e1: // the BEGIN line is whole, the END line is not
				check(s[:i], c.before+Marker)
			default:
				check(s[:i], c.before+Marker+c.after[:i-e1])
			}
		}
	}
}
