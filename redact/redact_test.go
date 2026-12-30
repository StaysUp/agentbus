package redact

import (
	"strings"
	"testing"
)

// Every key here is made up, in the shape of a real one.

// Each kind of credential is hidden, whole, in the sentence a vendor or a
// proxy would quote it in, and the sentence stays readable.
func TestHidesEachShape(t *testing.T) {
	for _, c := range []struct {
		name, in, key, keep string
	}{
		{"Anthropic", "invalid x-api-key sk-ant-api03-FAKEfake0123456789FAKEfake0123456789-AbCdEf_xyz given",
			"sk-ant-api03-FAKEfake0123456789", "invalid x-api-key "},
		{"Anthropic, cut by an error's bound", "invalid key sk-ant-api03-AbCd",
			"sk-ant-api03-AbCd", "invalid key "},
		{"OpenAI project", "Incorrect API key provided: sk-proj-FAKEfake0123456789FAKEfake0123456789abcd. You can find your API key at https://platform.openai.com/account/api-keys.",
			"sk-proj-FAKEfake0123456789", "You can find your API key at https://platform.openai.com/account/api-keys."},
		{"OpenAI, no kind", "Incorrect API key provided: sk-FAKEfake0123456789FAKEfake0123.",
			"sk-FAKEfake0123456789", "Incorrect API key provided: "},
		{"OpenRouter", "No auth credentials found for sk-or-" + "v1-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			"0123456789abcdef0123456789abcdef", "No auth credentials found for "},
		{"Google", "Consumer 'api_key:AIzaSyFAKEfake0123456789FAKEfake01234' has been suspended.",
			"AIzaSyFAKEfake0123456789", "Consumer 'api_key:"},
		{"Google, no name", "API key not valid: AIzaSyFAKEfake0123456789FAKEfake01234",
			"AIzaSyFAKEfake0123456789", "API key not valid: "},
		{"xAI", "Incorrect API key provided: xai-FAKEfake0123456789FAKEfake0123456789FAKEfake0123456789.",
			"xai-FAKEfake0123456789", "Incorrect API key provided: "},
		{"GitHub classic", "Bad credentials ghp_FAKEfake0123456789FAKEfake0123456789",
			"ghp_FAKEfake0123456789", "Bad credentials "},
		{"GitHub OAuth", "token gho_FAKEfake0123456789FAKEfake0123456789 revoked",
			"gho_FAKEfake0123456789", " revoked"},
		{"GitHub app", "ghs_FAKEfake0123456789FAKEfake0123456789 expired",
			"ghs_FAKEfake0123456789", " expired"},
		{"GitHub fine-grained", "github_pat_11FAKEFAKE0123456789_FAKEfake0123456789FAKEfake0123456789 refused",
			"github_pat_11FAKEFAKE0123456789", " refused"},
		{"AWS", "The security token included in the request is invalid: AKIAIOSFODNN7EXAMPLE",
			"AKIAIOSFODNN7EXAMPLE", "The security token included in the request is invalid: "},
		{"AWS temporary", "key ASIAFAKEFAKEFAKE0123 expired", "ASIAFAKEFAKEFAKE0123", " expired"},
		{"Slack app-level", "slack: invalid_auth for xapp-1-A0123456789-1234567890123-FAKEfake0123456789",
			"FAKEfake0123456789", "slack: invalid_auth for "},
		{"AWS, between underscores", "denied_AKIAIOSFODNN7EXAMPLE_rejected", "AKIAIOSFODNN7EXAMPLE", "denied_[hidden]_rejected"},
		{"AWS, an underscore after it only", "denied AKIAIOSFODNN7EXAMPLE_rejected", "AKIAIOSFODNN7EXAMPLE", "denied [hidden]_rejected"},
		{"AWS, two glued by an underscore", "AKIAIOSFODNN7EXAMPLE_ASIAFAKEFAKEFAKE0123_x", "FAKE0123", "_x"},
		{"Bearer", "refused header Authorization: Bearer fakeToken0123456789.abc", "fakeToken0123456789", "refused header Authorization: "},
		{"Bearer alone", "sent Bearer fake.token.0123456789 and was refused", "fake.token.0123456789", " and was refused"},
		{"JWT", "jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJmYWtlIn0.FAKEsignature0123456789_-abc is expired",
			"eyJzdWIiOiJmYWtlIn0", " is expired"},
		{"AgentBus turn token", "refused abt_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef here",
			"0123456789abcdef0123456789abcdef", " here"},
		{"AgentBus stand-in", "unknown stand-in abs_a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4", "a1b2c3d4e5f60718293a4b5c6d7e8f90", "unknown stand-in "},
		{"AgentBus runner turn", "abr_run_1.att_2.1.0123456789abcdef0123456789abcdef is not current",
			"0123456789abcdef0123456789abcdef", " is not current"},
		{"AgentBus turns", "abq_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef refused", "0123456789abcdef0123", " refused"},
		{"X-Api-Key quoted", `proxy: invalid X-Api-Key: fake-value-0123 for upstream`, "fake-value-0123", "proxy: invalid X-Api-Key: "},
		{"api_key quoted", `{"error":"bad api_key: \"some value here\""}`, "some value here", `{"error":"bad api_key: `},
		{"api_key in raw JSON", `{"detail":"refused","api_key\":\"FAKEvalue0123\""}`, "FAKEvalue0123", `{"detail":"refused","api_key`},
		{"Authorization, a token of letters only", "refused Authorization: Bearer abcdefghijklmnopqrstuvwx here", "abcdefghijklmnopqrstuvwx", "refused Authorization: "},
		{"a quoted value with an escaped quote", `password="first\"second0123" end`, "second0123", "password="},
		{"a flag's quoted value with an escaped quote", `run --token "first\"second0123" end`, "second0123", "run --token "},
		{"a URL password holding an @", "connect postgres://alice:first@second0123@db.example/app refused", "second0123", "@db.example/app refused"},
		{"Bearer of letters only, no header name", "refused Bearer ABCDEFGHIJKLMNOPQRSTUVWXYZabcdef", "ABCDEFGHIJKLMNOP", "refused Bearer "},
		{"Bearer, small letters only", "refused Bearer abcdefghijklmnopqrstuvwxyz", "abcdefghijklmnop", "refused Bearer "},
		{"Basic of letters only", "refused Basic YWJjOmRlZmdo", "YWJjOmRlZmdo", "refused Basic "},
		{"Bearer double-quoted", `sent Bearer "fake.token.0123456789" and was refused`, "fake.token.0123456789", `sent Bearer "[hidden]" and was refused`},
		{"Bearer single-quoted", `sent Bearer 'fake.token.0123456789' and was refused`, "fake.token.0123456789", `sent Bearer '[hidden]' and was refused`},
		{"Bearer JSON-escaped quote", `{"error":"invalid Bearer \"fake.token.0123456789\""}`, "fake.token.0123456789", `{"error":"invalid Bearer \"[hidden]\""}`},
		{"Basic double-quoted", `sent Basic "YWJjOmRlZmdo" and was refused`, "YWJjOmRlZmdo", `sent Basic "[hidden]" and was refused`},
		{"Bearer nested after quoted lookalike", `sent Bearer "tokens-Bearer fake.token.0123456789"`, "fake.token.0123456789", `sent Bearer "`},
		{"a named value on the next line", "{\"detail\":\"refused\",\"api_key\":\n\"FAKEproxy0123456789\"}", "FAKEproxy0123456789", `{"detail":"refused"`},
		// A header line: its value is hidden to the end of the line.
		{"a named value with a semicolon", "X-Api-Key: FAKEproxy;secondPart0123456789 refused", "secondPart0123456789", "X-Api-Key: "},
		{"a JWT with spaces in its JSON", "refused eyAiYWxnIjogIkhTMjU2IiB9.eyAic3ViIjogInNhbXBsZSIgfQ.FAKEsignature0123456789", "eyAic3ViIjogInNhbXBsZSIgfQ", "refused "},
		{"a JWT with line breaks in its JSON", "refused ewogICJhbGciOiAibm9uZSIKfQ.ewogICJzdWIiOiAieCIKfQ. now", "ewogICJzdWIiOiAieCIKfQ", " now"},
		{"a key after x-api-key, a semicolon after it", "invalid x-api-key sk-ant-api03-FAKEfake0123456789; you sent", "FAKEfake0123456789", "invalid x-api-key [hidden]; you sent"},
		{"api-key header", "api-key=FAKEazure0123 rejected", "FAKEazure0123", "api-key="},
		{"prefixed token flag", "gh auth login --github-token FAKEghflag0123456789", "FAKEghflag0123456789", "--github-token "},
		{"prefixed password flag", "psql --db-password FAKEdbpass0123456789", "FAKEdbpass0123456789", "--db-password "},
		{"prefixed secret flag", "oauth --client-secret FAKEsecret0123456789", "FAKEsecret0123456789", "--client-secret "},
		{"credential flag", "failed with --credential top-secret-val", "top-secret-val", "failed with --credential "},
		// #564: a passphrase is hidden as a password is, in each shape
		// ssh-keygen, gpg or a signing step can quote it in.
		{"passphrase named", "ssh-keygen: incorrect passphrase supplied; passphrase=FAKEhorse0123456789", "FAKEhorse0123456789", "ssh-keygen: incorrect passphrase supplied; passphrase="},
		{"passphrase flag", "gpg --batch --passphrase FAKEhorse0123456789 --decrypt f.gpg: failed", "FAKEhorse0123456789", "gpg --batch --passphrase "},
		{"prefixed passphrase flag", "sign --key-passphrase FAKEhorse0123456789 failed", "FAKEhorse0123456789", "sign --key-passphrase "},
		{"passphrase in JSON", `{"passphrase": "FAKEhorse0123456789"}`, "FAKEhorse0123456789", `{"passphrase": `},
		{"passphrases in JSON", `{"passphrases": "FAKEhorse0123456789"}`, "FAKEhorse0123456789", `{"passphrases": `},
		{"passphrase environment variable", "SSH_PASSPHRASE=FAKEhorse0123456789", "FAKEhorse0123456789", "SSH_PASSPHRASE="},
		{"passphrase header", "X-Passphrase: FAKEhorse0123456789", "FAKEhorse0123456789", "X-Passphrase: "},
		{"passphrase header mid-text", "proxy refused X-Key-Passphrase: FAKEhorse0123456789 here", "FAKEhorse0123456789", "proxy refused X-Key-Passphrase: "},
		{"underscore-prefixed flag", "failed with --client_secret top-secret-val", "top-secret-val", "failed with --client_secret "},
		{"single-dash prefixed flag", "failed with -github-token FAKEghflag0123456789", "FAKEghflag0123456789", "-github-token "},
		{"PyPI", "upload failed with pypi-AgEIcHlwaS5vcmcCJGQ1ZTIzNDU2LTc4OWEtNGJjZC1lZjAxLTIzNDU2Nzg5MGFiYwACJXsicGVybWlzc2lvbnMiOiAidXNlciIsICJ2ZXJzaW9uIjogMX0AAAYgFAKE1234567890abcdefghijklmnop",
			"AgEIcHlwaS5vcmcCJGQ1ZTIzNDU2", "upload failed with "},
		{"PyPI, a word glued straight before it, no space", "uploadpypi-AgEIcHlwaS5vcmcCJGQ1ZTIzNDU2LTc4OWEtNGJjZC1lZjAxLTIzNDU2Nzg5MGFiYwACJXsicGVybWlzc2lvbnMiOiAidXNlciIsICJ2ZXJzaW9uIjogMX0AAAYgFAKE1234567890abcdefghijklmnop",
			"AgEIcHlwaS5vcmcCJGQ1ZTIzNDU2", "upload"},
		{"Docker Hub", "login failed with dckr_pat_fakeToken0123456789abcdefgh",
			"fakeToken0123456789abcdefgh", "login failed with "},
		{"Docker Hub, a word glued straight before it, no space", "loginfaileddckr_pat_fakeToken0123456789abcdefgh",
			"fakeToken0123456789abcdefgh", "loginfailed"},
		{"DigitalOcean", "auth failed with dop_v1_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			"0123456789abcdef0123456789abcdef", "auth failed with "},
		{"DigitalOcean, a word glued straight after it, no space", "auth failed with dop_v1_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef_rejected",
			"0123456789abcdef0123456789abcdef", "auth failed with "},
		{"DigitalOcean, a word glued straight before it, no space", "authfaileddop_v1_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			"0123456789abcdef0123456789abcdef", "authfailed"},
		{"SendGrid", "mail failed with SG.0123456789abcdefghijkl.0123456789abcdefghijklmnopqrstuvwxyzABCDEFG",
			"0123456789abcdefghijkl", "mail failed with "},
		{"SendGrid, a word glued straight after it, no space", "mail failed with SG.0123456789abcdefghijkl.0123456789abcdefghijklmnopqrstuvwxyzABCDEFG_rejected",
			"0123456789abcdefghijkl", "mail failed with "},
		{"SendGrid, a word glued straight before it, no space", "mailfailedSG.0123456789abcdefghijkl.0123456789abcdefghijklmnopqrstuvwxyzABCDEFG",
			"0123456789abcdefghijkl", "mailfailed"},
		// Found in review, 2026-12-14 (round 3): a lookalike glued right
		// before a real token, with no separator, can share enough of the
		// real token's own fixed-width prefix that the first (lookalike)
		// match's exact-count body runs on into it and eats it, so the
		// non-overlapping scan never looks for the real token at its own
		// start and misses it whole, leaving its secret body exposed.
		{"DigitalOcean, a lookalike glued right before the real token eats its prefix",
			"dop_v1_" + strings.Repeat("1", 63) + "dop_v1_" + strings.Repeat("a", 64),
			strings.Repeat("a", 64), ""},
		{"SendGrid, a lookalike glued right before the real token eats its prefix",
			"SG." + strings.Repeat("z", 21) + "SG." + strings.Repeat("c", 22) + "." + strings.Repeat("d", 43),
			strings.Repeat("d", 43), ""},
		// Found in review of #604: a JWT-shaped fragment right before a
		// real JWT reads the real one's header as its payload, and the
		// non-overlapping scan then never sees the real signature.
		{"a JWT, a fragment before it reads its header as a payload",
			"invalid_auth_eyJhbGciOiJub25lIn0.eyJhbGciOiJub25lIn0.eyJzdWIiOiIxIn0.FAKEsignature0123456789_-abc",
			"FAKEsignature", "invalid_auth_"},
		{"a JWT, the same with a space before the fragment",
			"invalid_auth eyJhbGciOiJub25lIn0.eyJhbGciOiJub25lIn0.eyJzdWIiOiIxIn0.FAKEsignature0123456789_-abc",
			"FAKEsignature", "invalid_auth "},
		{"a JWT glued by an underscore to the signature of one before it",
			"refused eyJhbGciOiJub25lIn0.eyJzdWIiOiIxIn0.sig_eyJhbGciOiJub25lIn0.eyJzdWIiOiIxIn0.FAKEsignature0123456789_-abc",
			"FAKEsignature", "refused "},
	} {
		got := String(c.in)
		if strings.Contains(got, c.key) || !strings.Contains(got, Marker) || !strings.Contains(got, c.keep) {
			t.Errorf("%s:\n in  %q\n got %q\nwant %q gone and %q kept", c.name, c.in, got, c.key, c.keep)
		}
		if again := String(got); again != got {
			t.Errorf("%s: a second pass changed %q to %q", c.name, got, again)
		}
	}
}

// An AWS key id is matched only where no letter or digit comes before it: a
// word that merely ends in the letters AKIA is left alone, while an underscore
// before the key still counts as a boundary (TestHidesEachShape).
func TestAWSKeyIDNeedsNoLetterBefore(t *testing.T) {
	for _, in := range []string{
		"XAKIAIOSFODNN7EXAMPLE",
		"9ASIAFAKEFAKEFAKE0123 expired",
	} {
		if got := String(in); got != in {
			t.Errorf("a word ending in an AWS prefix was changed: in %q got %q", in, got)
		}
	}
}

// A PEM private key is hidden from its BEGIN line through its END line,
// whatever is between. A key cut before its END is hidden to the end of the
// text; one whose BEGIN was cut, from the start of the text or the PEM line
// before its END (the Shapes rule and pemEnds). Each review finding on #229
// has its case, named after it.
func TestHidesPrivateKeys(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"whole", "SyntaxError: Unexpected token - in JSON at position 0: -----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCFAKEfake0123456789\nFAKEtail0123==\n-----END PRIVATE KEY-----\n    at JSON.parse",
			"SyntaxError: Unexpected token - in JSON at position 0: [hidden]\n    at JSON.parse"},
		{"in quoted text", `{"error":"cannot parse \"-----BEGIN RSA PRIVATE KEY-----\\nMIIEowIBAAKCAQEAFAKEfake0123456789\\n-----END RSA PRIVATE KEY-----\\n\" here"}`,
			`{"error":"cannot parse \"[hidden]\\n\" here"}`},
		{"cut before its end", "load key: -----BEGIN OPENSSH PRIVATE KEY----- b3BlbnNzaC1rZXktdjEAAAAABFAKEfake0123456789 (cut)",
			"load key: [hidden]"},
		{"encrypted, cut before its end", "-----BEGIN RSA PRIVATE KEY-----\nProc-Type: 4,ENCRYPTED\nDEK-Info: AES-128-CBC,0123ABCD\n\nMIIEpAIBAAKCAQEAFAKEfake0123456789 (cut)",
			"[hidden]"},
		{"its start cut", "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCFAKEfake0123456789\nFAKEtail0123==\n-----END EC PRIVATE KEY-----\nError: could not load the key",
			"[hidden]\nError: could not load the key"},
		// CodeRabbit, first round.
		{"cut before its end, a Comment with punctuation", "-----BEGIN PGP PRIVATE KEY BLOCK-----\nVersion: GnuPG v2\nComment: <ops@example.com> (laptop)\n\nlQOYBFAKEfake0123456789abcdef (cut)",
			"[hidden]"},
		{"its start cut, body lines ending in white space", "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCFAKEbody01234 \t\nFAKEtail0123==  \n-----END RSA PRIVATE KEY-----\nError: the key could not be read",
			"[hidden]\nError: the key could not be read"},
		// The second key's BEGIN line is missing, so the two cannot be told
		// from one key: the error line between them is hidden with them.
		{"cut before its end, then a later key's end", "-----BEGIN PRIVATE KEY-----\nMIIEvQFAKEfirst0123456789 (cut)\nError: the key could not be read\nMIIEvQIBADANBgkqhkiFAKEsecond0123\n-----END PRIVATE KEY-----",
			"[hidden]"},
		// CodeRabbit, second round.
		{"in quoted text, slashes escaped", `{"error":"cannot parse \"-----BEGIN PRIVATE KEY-----\\nMIIEvQIBADAN\/REVGFAKEleak0123456789\/x+\\n-----END PRIVATE KEY-----\\n\" here"}`,
			`{"error":"cannot parse \"[hidden]\\n\" here"}`},
		{"in quoted text, slashes escaped, cut before its end", `{"error":"cannot parse \"-----BEGIN PRIVATE KEY-----\\nMIIEvQIBADAN\/REVGFAKEleak0123456789 (cut)`,
			`{"error":"cannot parse \"[hidden]`},
		{"in quoted text, slashes escaped, its start cut", `FAKEhead01\/REVGFAKEleak0123456789\\nFAKEtail0123==\\n-----END PRIVATE KEY-----\\n\" here"}`,
			`[hidden]\\n\" here"}`},
		{"its start cut, short body lines", "FAKEshort001\nFAKEshort002\nFAKEshort003\n-----END PRIVATE KEY-----\nError: could not load the key",
			"[hidden]\nError: could not load the key"},
		// sushant-me.
		{"cut before its end, a header with no space", "-----BEGIN PGP PRIVATE KEY BLOCK-----\nVersion:GnuPG\n\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCFAKEfake0123456789 (cut)",
			"[hidden]"},
		{"cut before its end, an empty header", "-----BEGIN PGP PRIVATE KEY BLOCK-----\nComment:\n\nlQOYBFAKEfake0123456789abcdef (cut)",
			"[hidden]"},
		// An error line after a key cut before its END is hidden with it: the
		// key runs to the edge of the text.
		{"cut before its end, an error line after it", "-----BEGIN PRIVATE KEY-----\nMIIEvQFAKEfake0123\ncould not parse the key",
			"[hidden]"},
		// A whole key ends at its own END line, so the text between two keys
		// stays.
		{"two keys, a line between them", "-----BEGIN PRIVATE KEY-----\nFAKEone0123\n-----END PRIVATE KEY-----\nError: two keys\n-----BEGIN EC PRIVATE KEY-----\nFAKEtwo0123\n-----END EC PRIVATE KEY-----",
			"[hidden]\nError: two keys\n[hidden]"},
		// A key cut before its END runs to the end of the text, a certificate
		// after it too: hiding more is the safe way.
		{"cut before its end, then a certificate", "-----BEGIN PRIVATE KEY-----\nMIIEvQFAKEcut0123 (cut)\n-----BEGIN CERTIFICATE-----\nMIIDdzCCAl+gAwIBAgIE\n-----END CERTIFICATE-----",
			"[hidden]"},
		{"a certificate, then a key whose start was cut", "-----BEGIN CERTIFICATE-----\nMIIDdzCCAl+gAwIBAgIE\n-----END CERTIFICATE-----\nFAKEtail0123==\n-----END PRIVATE KEY-----\nError: could not load the key",
			"-----BEGIN CERTIFICATE-----\nMIIDdzCCAl+gAwIBAgIE\n-----END CERTIFICATE-----[hidden]\nError: could not load the key"},
	} {
		got := String(c.in)
		if got != c.want {
			t.Errorf("%s:\n in  %q\n got %q\nwant %q", c.name, c.in, got, c.want)
		}
		if again := String(got); again != got {
			t.Errorf("%s: a second pass changed %q to %q", c.name, got, again)
		}
	}
}

// Wherever a bound cuts a text that holds a private key, at its start (a
// tail of stderr) or at its end (an error's bound), nothing of the key is
// left, whatever its headers and body hold: what is left is the text around
// the key and one Marker. This holds the rule of the PEM key shape and
// pemEnds, that the content of a key is never read.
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
				t.Errorf("in  %q\n got %q\nwant %q", in, got, want)
			}
		}
		for i := 0; i <= len(s); i++ {
			// Its start cut at i.
			switch {
			case i <= b0:
				check(s[i:], c.before[i:]+Marker+c.after)
			case i <= e0: // the END line is whole
				check(s[i:], Marker+c.after)
			default: // only a part of the END line is left, or none
				check(s[i:], s[i:])
			}
			// Its end cut at i.
			switch {
			case i < b1: // only a part of the BEGIN line is left, or none
				check(s[:i], s[:i])
			case i < e1:
				check(s[:i], c.before+Marker)
			default:
				check(s[:i], c.before+Marker+c.after[:i-e1])
			}
		}
	}
}

// Ordinary text, ids, hashes, a commit, blockchain addresses and a
// transaction signature pass unchanged: whole, never cut.
func TestOrdinaryTextPassesUnchanged(t *testing.T) {
	for _, s := range []string{
		"Error: the token expired",
		"Basic authentication failed for this user",
		"request failed with status 401: invalid x-api-key",
		"Your credit balance is too low to access the Anthropic API.",
		"Rate limit reached for gpt-x in organization org-FAKE on tokens per min.",
		"the agent exited with code 2 and wrote no reason to its error output",
		"overloaded_error: Overloaded",
		"end_turn",
		// Linux Mint's XApp, not a Slack app-level token: those are xapp-1-...
		"/usr/libexec/xapp-sn-watcher failed to start",
		"unable to locate package xapp-gtk3-module",
		"invalid xapp-descriptor.json",
		"turn t_0123456789abcdef in session s_0123456789abcdef of workspace ws_3bb47fa82f20e47b",
		"event evt_tn_job_0123456789abcdef, folder fld_0123456789abcdef, machine con_0123456789abcdef",
		"sha256 e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		"commit 35840a5f0c3e8b1d2a4f6e7c9b0a1d2e3f4a5b6c on main",
		"changeset 9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
		"Ethereum address 0xdAC17F958D2ee523a2206206994597C13D831ec7",
		"Solana address TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA",
		"signature 5VERv8NMvzbJMEkV8xnrLkEaWRtSz9CosKDYjCJjBRnbJLgp8uirBgmQpjKhoR4tjF3ZpRzrFmBV6UjKdiSZkQUW",
		"the task-runner-0123456789abcdef0123 and disk-image-0123456789abcdef0123 stopped",
		"abr_copy abr_placeholder",
		"GET https://api.example.com:8443/v1/models failed",
		"a long word: Pneumonoultramicroscopicsilicovolcanoconiosis",
		"request rejected: max_tokens=4096 is more than this model allows",
		"cli run --max-tokens 4096 rejected",
		"usage: input_tokens: 5, output_tokens: 1",
		"Bearer tokens and Basic authentication are both refused",
		`Bearer "tokens" and Basic "authentication" are both refused`,
		"-----BEGIN CERTIFICATE-----\nMIIDdzCCAl+gAwIBAgIEAgAAuTANBgkqhkiG9w0BAQUFADBaMQswCQYDVQQGEwJJ\n-----END CERTIFICATE-----",
		"-----BEGIN PUBLIC KEY-----\nMIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA\n-----END PUBLIC KEY-----",
		"the key file must hold a PEM private key",
		"upload failed for pypi-release-candidate-2026-build",
		// A run of capitals longer than an AWS key id that starts like one
		// is a word, not a key with letters after it (#644).
		"region ASIAPACIFICREGIONSERVERS is down",
		// A prefix inside a longer word is no prefix, underscore or not (#570).
		"myxoxb-1234567890-abcdefghij and task_list_ghp_cache stay",
		"set use_hf_hub_download and my_npm_config_cache_dir",
		// AgentBus's own prefixes inside snake_case names (review of #604).
		"mean_abs_percentage_error",
		"get_abs_path_from_config(x)",
		"user_abt_experiment_group_name",
		"mean_abs_percentage_error_v2",
		"test_abs_path_resolution_2024",
		"max_abs_tolerance_1e-6_check",
		"mean_abs_error_top10_results",
		"",
	} {
		if got := String(s); got != s {
			t.Errorf("changed:\n in  %q\n got %q", s, got)
		}
	}
}

// ErrorText's rule after a scheme (#252).
// A credential after Bearer/Basic is hidden, whatever its length or letters:
// only a word of schemeWords is kept ("Bearer or Basic"), so a short word of
// small letters is hidden too.
func TestSchemeHidesShortCredentials(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Bearer a", "Bearer a"},
		{"Bearer abc", "Bearer " + Marker},
		{"Bearer x", "Bearer " + Marker},
		{"Bearer a1b2c3d", "Bearer " + Marker},
		{"Basic  a1", "Basic  " + Marker},
		{"Bearer abcdefghij", "Bearer " + Marker},
		{"Bearer abcdefghijklmno", "Bearer " + Marker},
		{"Bearer abcdefghijklmnop", "Bearer " + Marker},
		{"refused Bearer MixedCase0123 and more", "refused Bearer " + Marker + " and more"},
		{"Bearer abc123secret failed, please check", "Bearer " + Marker + " failed, please check"},
	} {
		got := ErrorText(c.in)
		if got != c.want {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
		if again := ErrorText(got); again != got {
			t.Errorf("%q: a second pass changed %q to %q", c.in, got, again)
		}
	}
}

// ErrorText's rule after a scheme (#252).
// The prose exception covers only the case forms diagnostics write: small
// letters, or a capital first. Other casings were hidden before #252 and stay
// hidden, so a credential spelled AUTHENTICATION does not pass through.
func TestSchemeProseCaseForms(t *testing.T) {
	for in, want := range map[string]string{
		"Bearer AUTHENTICATION":         "Bearer " + Marker,
		"Bearer aUTHENTICATION":         "Bearer " + Marker,
		"Bearer TOKENS are disabled":    "Bearer " + Marker + " are disabled",
		"Basic Authentication required": "Basic Authentication required",
		"Bearer Credentials expired":    "Bearer Credentials expired",
	} {
		if got := ErrorText(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// ErrorText's rule after a scheme (#252).
// Ordinary diagnostics stay readable: the scheme's own nouns after a
// capitalized scheme, and ordinary English after a lowercase basic/bearer.
func TestSchemeKeepsProse(t *testing.T) {
	for _, s := range []string{
		"Basic authentication failed",
		"Bearer token is required.",
		"Bearer supported, Basic enabled",
		`{"error":"Bearer token is required","code":401}`,
		"Basic authorization failed",
		"Bearer authorization header is missing",
		"Basic credentials are invalid",
		"Bearer tokens are disabled",
		"Basic auth required",
		"Bearer token expired",
		"Bearer",
		"Bearer ",
		// Words of the list after the scheme.
		"Bearer or Basic",
		"Bearer header missing",
	} {
		if got := ErrorText(s); got != s {
			t.Errorf("changed %q to %q", s, got)
		}
	}
	// The first other word on the line is hidden, whatever it looks like: a second scheme word's credential, a
	// path, a status code, and the English after a lowercase "basic" too.
	for in, want := range map[string]string{
		"Basic setup failed":                        "Basic " + Marker + " failed",
		"Bearer Bearer abc":                         "Bearer Bearer " + Marker,
		"Basic Bearer x":                            "Basic Bearer " + Marker,
		"Basic auth /v1/users failed":               "Basic auth " + Marker + " failed",
		"Basic authentication 401":                  "Basic authentication " + Marker,
		"a basic requirement":                       "a basic " + Marker,
		"basic validation failed":                   "basic " + Marker + " failed",
		"Basic authentication failed for this user": "Basic authentication failed for " + Marker + " user",
		"Bearer tokens and Basic auth are both off": "Bearer tokens and Basic auth are " + Marker + " off",
	} {
		if got := ErrorText(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// ErrorText's rule after a scheme (#252).
// A credential after a prose word is still hidden, and only that credential:
// "Basic authentication <credential>" hides the credential, while the
// English after a prose word (failed, are, required) stays whole.
func TestSchemeHidesAfterProseWord(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Basic authentication dXNlcjpwYXNzd29yZA==", "Basic authentication " + Marker},
		{"Bearer credentials sk1234567890abcdef", "Bearer credentials " + Marker},
		{"Basic authentication a1b2c3d", "Basic authentication " + Marker},
		{"Bearer authorization FAKEtoken0123456789 was rejected", "Bearer authorization " + Marker + " was rejected"},
	} {
		got := ErrorText(c.in)
		if got != c.want {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
		if again := ErrorText(got); again != got {
			t.Errorf("%q: a second pass changed %q to %q", c.in, got, again)
		}
	}
	// The English after a prose word is not the credential.
	for _, s := range []string{
		"Basic authentication failed",
		"Bearer credentials are invalid",
		"Basic authentication required",
		"Bearer authorization header is missing",
	} {
		if got := ErrorText(s); got != s {
			t.Errorf("changed %q to %q", s, got)
		}
	}
}

// ErrorText's rule after a scheme (#252).
// The scheme matches case-insensitively: bearer, BEARER, basic and BASIC all
// count as schemes, and short credentials after them are hidden. Lowercase
// "basic" is ordinary English as often as it is a scheme, and the word
// after it is hidden all the same.
func TestSchemeCaseInsensitive(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		// Case-insensitive scheme matching hides short credentials.
		{"bearer abcdefghij", "bearer " + Marker},
		{"BEARER abcdefghij", "BEARER " + Marker},
		{"BASIC abcdefghij", "BASIC " + Marker},
		{"bearer Bearer sk1234567890abcdef", "bearer Bearer " + Marker},
		{"Basic Bearer sk1234567890abcdef", "Basic Bearer " + Marker},
		{"a basic requirement", "a basic " + Marker},
		{"basic validation failed", "basic " + Marker + " failed"},
		// Slash credentials and long digit runs are still hidden after prose.
		{"Basic authentication ab/cd123", "Basic authentication " + Marker},
		{"Bearer credentials 12345678", "Bearer credentials " + Marker},
		// So are paths and status codes: only a word of the list is kept.
		{"Basic auth /v1/users failed", "Basic auth " + Marker + " failed"},
		{"Basic authentication 401", "Basic authentication " + Marker},
	} {
		got := ErrorText(c.in)
		if got != c.want {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
		if again := ErrorText(got); again != got {
			t.Errorf("%q: a second pass changed %q to %q", c.in, got, again)
		}
	}
}

// ErrorText's rule after a scheme (#252).
// A credential after Bearer/Basic is hidden when the separator is written
// as an escape (\uXXXX or %XX), and short credentials are not exempt (#252).
// Every word but those of the list is hidden. Escaped prose stays readable,
// matching the raw case. Quoted (\uXXXX) and unquoted (%XX) escaped-space
// forms behave the same, and an escaped line break separates like a raw one.
func TestSchemeAfterEscapedSeparator(t *testing.T) {
	for in, want := range map[string]string{
		// A short word of letters is hidden too.
		`Bearer\u0020abc`: `Bearer\u0020` + Marker,
		`Bearer%20abc`:    `Bearer%20` + Marker,
		`Basic\u0009x`:    `Basic\u0009` + Marker,
		`Basic%09x`:       `Basic%09` + Marker,
		// Longer runs and mixed-case/digit values are hidden.
		`Bearer\u0020abcdefghij`: `Bearer\u0020` + Marker,
		`Bearer%20Abcdefgh`:      `Bearer%20` + Marker,
		`Basic\u0009a1b2c3d`:     `Basic\u0009` + Marker,
		// Escaped prose stays readable.
		`Bearer\u0020authentication failed`:  `Bearer\u0020authentication failed`,
		`Bearer%20tokens are disabled`:       `Bearer%20tokens are disabled`,
		`Basic\u0009credentials are invalid`: `Basic\u0009credentials are invalid`,
		// A credential after an escaped prose word is still hidden.
		`Bearer\u0020credentials\u0020sk1234567890ab`: `Bearer\u0020credentials\u0020` + Marker,
	} {
		if got := ErrorText(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	// An escaped line break separates like a raw one: not a credential.
	for _, in := range []string{
		`Bearer\nfakeToken0123456789`,
		`Bearer\u000afakeToken0123456789`,
		`Bearer%0AfakeToken0123456789`,
	} {
		if got := ErrorText(in); got != in {
			t.Errorf("%q: changed to %q", in, got)
		}
	}
}

// A value the caller knows is secret is hidden wherever it is, but not one
// too short to tell from a word.
func TestHidesKnownValues(t *testing.T) {
	main := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b856"
	got := String("token "+main+" refused, and abc too", main, "abc")
	if got != "token "+Marker+" refused, and abc too" {
		t.Fatalf("got %q", got)
	}
}

// shapeSamples are a made-up key of each row, as its vendor writes it.
var shapeSamples = map[string]string{
	"an Anthropic key":                   "sk-ant-api03-FAKEfake0123",
	"an OpenRouter key":                  "sk-or-v1-FAKEfake0123",
	"an OpenAI key":                      "sk-proj-FAKEfake0123456789",
	"a Google API key":                   "AIzaSyFAKEfake0123456789FAKEfake01234",
	"an xAI key":                         "xai-FAKEfake0123456789FAKEfake",
	"a GitHub token":                     "ghp_FAKEfake0123456789FAKEfake0123456789",
	"an AWS access key id":               "AKIAIOSFODNN7EXAMPLE",
	"a JWT":                              "eyJhbGciOiJub25lIn0.eyJzdWIiOiJmYWtlIn0.",
	"an AgentBus token":                  "abt_0123456789abcdef0123456789abcdef",
	"a GitLab token":                     "glpat-FAKEfake0123456789Abcd",
	"a Hugging Face token":               "hf_FAKEfake0123456789FAKEfake0123456789",
	"an npm token":                       "npm_FAKEfake0123456789FAKEfake0123456789ab",
	"a Slack token":                      "xoxb-1234567890-1234567890123-FAKEfake0123456789",
	"a Stripe key":                       "sk_live_FAKEfake0123456789FAKEfake",
	"a PyPI API token":                   "pypi-FAKEfake0123456789FAKEfake",
	"a Docker Hub personal access token": "dckr_pat_FAKEfake0123456789",
	"a DigitalOcean token":               "dop_v1_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	"a SendGrid API key":                 "SG.0123456789abcdefghijkl.0123456789abcdefghijklmnopqrstuvwxyzABCDEFG",
	"a PEM private key":                  "-----BEGIN PRIVATE KEY-----\nMIIEFAKE\n-----END PRIVATE KEY-----",
}

// Every shape in the table has a case above: a new row needs one.
func TestEveryShapeIsTested(t *testing.T) {
	names := map[string]bool{}
	for _, sh := range Shapes {
		names[sh.Name] = true
	}
	samples := shapeSamples
	for _, sh := range Shapes {
		s, ok := samples[sh.Name]
		if !ok {
			t.Errorf("shape %q has no sample", sh.Name)
			continue
		}
		if !sh.re.MatchString(s) || !sh.mayMatch(s) || String("x "+s+" y") != "x "+Marker+" y" {
			t.Errorf("shape %q: %q gives %q", sh.Name, s, String("x "+s+" y"))
		}
		// An error can glue a word to the key with an underscore, as in
		// invalid_auth_xoxb-...: the key is hidden and the underscore
		// stays the text's (#570).
		if got := String("invalid_auth_" + s + " y"); got != "invalid_auth_"+Marker+" y" {
			t.Errorf("shape %q after an underscore: %q gives %q", sh.Name, s, got)
		}
	}
	for n := range samples {
		if !names[n] {
			t.Errorf("sample %q names no shape", n)
		}
	}
}

// A row the expression cannot skip to by a literal prefix has hints, so a
// text without them is not read byte by byte; and each row's sample holds
// one of its hints, or the row would never look at it.
func TestEveryShapeHasALiteralToSkipTo(t *testing.T) {
	for _, sh := range Shapes {
		if sh.re == ownShape {
			continue // mayHoldOwn looks for it
		}
		if prefix, _ := sh.re.LiteralPrefix(); prefix == "" && sh.hints == nil {
			t.Errorf("shape %q has no literal prefix and no hints", sh.Name)
		}
	}
	for _, s := range []string{
		"sk-ant-api03-FAKEfake0123", "gho_FAKEfake0123456789FAKEfake0123456789",
		"github_pat_FAKEfake0123456789FAKEfake", "ASIAFAKEFAKEFAKE0123",
		"ewogICJhbGciOiAibm9uZSIKfQ.ewogICJzdWIiOiAiMSIKfQ.", "abp_0123456789abcdef0123456789abcdef",
		"glptt-FAKEfake0123456789Abcd", "xapp-1-A0123456789-1234567890123-FAKEfake",
		"rk_test_FAKEfake0123456789FAKE",
	} {
		for _, sh := range Shapes {
			if sh.re.MatchString(s) && !sh.mayMatch(s) {
				t.Errorf("shape %q matches %q but holds none of its hints", sh.Name, s)
			}
		}
	}
}

// A cut ends at a space, so no part of a key is kept: the cut-off end of a
// key is too short for its shape and is no known value.
func TestCutKeepsNoPartWord(t *testing.T) {
	key := "AIzaSyFAKEfake0123456789FAKEfake01234"
	msg := strings.Repeat("x ", 500) + key
	got := Cut(msg, 1024)
	if strings.Contains(got, "AIza") || !strings.HasSuffix(got, "x (cut)") || len(got) > 1024+len(" (cut)") {
		t.Fatalf("cut %q", got[len(got)-40:])
	}
	if Cut("short", 1024) != "short" {
		t.Fatal("a short message changed")
	}
	if got := Cut(strings.Repeat("k", 2000), 1024); got != " (cut)" {
		t.Fatalf("one long word: %q", got)
	}
	if got := Cut(strings.Repeat("é", 600), 1023); strings.ContainsRune(got, '\uFFFD') {
		t.Fatalf("cut inside a character: %q", got)
	}
	if got := CutStart("FAKEfake0123 refused\nnext", true); got != " refused\nnext" {
		t.Fatalf("cut start %q", got)
	}
	if got := CutStart("whole text", false); got != "whole text" {
		t.Fatalf("uncut start %q", got)
	}
}

// CodeRabbit (round 4): only a name whose last word says it carries a
// credential does, so a person's name, a socket path or a URL is never
// remembered and hidden wherever it appears.
func TestSecretName(t *testing.T) {
	for name, want := range map[string]bool{
		"OPENAI_API_KEY": true, "ANTHROPIC_AUTH_TOKEN": true, "GITHUB_TOKEN": true, "DB_PASSWORD": true,
		"X-Api-Key": true, "Ocp-Apim-Subscription-Key": true, "Proxy-Authorization": true, "Cookie": true, "key": true,
		"GIT_AUTHOR_NAME": false, "SSH_AUTH_SOCK": false, "API_KEY_FILE": false, "X-Auth-Request-Redirect": false,
		"KEYMAP": false, "XKB_DEFAULT_LAYOUT": false, "": false,
		// Codex round 4, #7: a path to a file of credentials.
		"GOOGLE_APPLICATION_CREDENTIALS": false, "AWS_SHARED_CREDENTIALS_FILE": false,
		// #564: a passphrase is a secret as a password is; a file of one is not.
		"SSH_PASSPHRASE": true, "X-Passphrase": true, "GPG_PASSPHRASE_FILE": false,
	} {
		if got := SecretName(name); got != want {
			t.Errorf("SecretName(%q) = %v, want %v", name, got, want)
		}
	}
}

// Codex round 5, #7: a labelled value that starts like the marker but is not
// it is hidden; one that is exactly the marker is left as it is.
func TestLabelledValueLikeTheMarker(t *testing.T) {
	if got := String("api_key=[hiddenFAKE0123456789]"); strings.Contains(got, "FAKE0123") {
		t.Fatalf("String = %q", got)
	}
	if got := String("api_key=[hidden]"); got != "api_key=[hidden]" {
		t.Fatalf("String changed hidden values: %q", got)
	}
}

// JSON and Go's %q write a line break as \n, and a URL as %0A: a key that
// began a line follows a letter or a digit there. It is hidden as it is in
// the same text unquoted. Ordinary escaped text is left as it is. Made up.
func TestHidesAKeyAfterAnEscapedLineBreak(t *testing.T) {
	for _, key := range []string{
		"ghp_FAKEfake0123456789FAKEfake0123",
		"sk-ant-api03-FAKEfake0123456789FAKEfake",
		"sk-proj-FAKEfake0123456789FAKEfake",
		"AKIAFAKEFAKEFAKE1234",
		"AIzaFAKEfake0123456789FAKEfake01",
		"xoxb-FAKE-fake0123456789",
	} {
		for _, in := range []string{
			`{"detail":"Bad credentials\n` + key + `"}`,
			`unexpected reply "Bad credentials\r\n` + key + `"`,
			`"refused:\t` + key + `"`,
			"GET https://example.com/?q=Bad%20credentials%0A" + key + " failed",
			"GET https://example.com/?q=refused%20" + key + " failed",
		} {
			if got := String(in); strings.Contains(got, key) || !strings.Contains(got, Marker) {
				t.Errorf("String(%q) = %q, want the key hidden", in, got)
			}
		}
	}
	for _, s := range []string{
		`{"detail":"the token expired\nTry again"}`,
		`unexpected reply "line one\r\nline two\tend"`,
		"GET https://example.com/?q=a%20b%0Ac failed",
	} {
		if got := String(s); got != s {
			t.Errorf("changed:\n in  %q\n got %q", s, got)
		}
	}
}

// JSON writes the same line break as \u000a, and a space as \u0020 or a
// non-breaking \u00a0; Go's %q writes a form feed as \f. Every escape that
// writes a space is read, and one that does not (\u201c, %2F, %3D) is not, so
// ordinary text keeps its shape. Made up.
func TestHidesAKeyAfterAnyEscapedSpace(t *testing.T) {
	for _, key := range []string{
		"ghp_FAKEfake0123456789FAKEfake0123",
		"AKIAFAKEFAKEFAKE1234",
	} {
		for _, in := range []string{
			`{"detail":"Bad credentials\u000a` + key + `"}`,
			`{"detail":"Bad credentials\u000D` + key + `"}`,
			`{"detail":"refused\u0009` + key + `"}`,
			`{"detail":"refused\u0020` + key + `"}`,
			`{"detail":"Bad credentials\u00a0` + key + `"}`,
			`"refused:\f` + key + `"`,
			`"refused:\v` + key + `"`,
		} {
			if got := String(in); strings.Contains(got, key) || !strings.Contains(got, Marker) {
				t.Errorf("String(%q) = %q, want the key hidden", in, got)
			}
		}
	}
	for _, s := range []string{
		`{"detail":"key \u201cexpired\u201d, try again"}`,
		"GET https://example.com/a%2Fb?t=1%3D2 failed",
		`{"detail":"read \u000a3 lines"}`,
	} {
		if got := String(s); got != s {
			t.Errorf("changed:\n in  %q\n got %q", s, got)
		}
	}
}

// A key the escape's own letter starts was hidden before the shapes read the
// text a second way, and still is: a backslash, then an npm token or a
// Stripe restricted key, as in a path. Made up.
func TestStillHidesAKeyAfterABackslash(t *testing.T) {
	for _, key := range []string{
		"npm_FAKEfake0123456789FAKEfake0123456789",
		"rk_live_FAKEfake0123456789FAKE",
	} {
		for _, in := range []string{
			`open C:\cache\` + key + `: not found`,
			`{"path":"C:\\cache\\` + key + `"}`,
		} {
			if got := String(in); strings.Contains(got, key) || !strings.Contains(got, Marker) {
				t.Errorf("String(%q) = %q, want the key hidden", in, got)
			}
		}
	}
}

// A secret known by its place (after Bearer or Basic, after a flag, after a
// name, under a header's name) is hidden where the space or line break that
// makes the place is written as an escape, as it is in the same text
// unquoted. Each case is read both ways: unquoted it must be hidden already,
// which says the case is a real one. Made up.
func TestHidesASecretByItsPlaceAfterAnEscapedSpace(t *testing.T) {
	const value = "FAKEopaque0123456789FAKE"
	spaces := map[string]string{`\t`: "\t", `\u0020`: " ", `\u0009`: "\t", `%20`: " ", `%09`: "\t"}
	breaks := map[string]string{`\n`: "\n", `\r\n`: "\r\n", `\u000a`: "\n", `\u000D\u000A`: "\r\n", `%0A`: "\n", `%0D%0A`: "\r\n"}
	for _, c := range []struct {
		rule, text       string // ~ is where the escape goes
		atSpace, atBreak bool   // which escapes make the place
	}{
		{"scheme", "sent Bearer" + "~" + value + " and was refused", true, false},
		{"scheme", "sent Basic" + "~" + value + " and was refused", true, false},
		{"flag", "ran tool --password" + "~" + value, true, true},
		{"flag", "ran tool" + "~" + "--password " + value, true, true},
		{"flag", "ran tool" + "~" + "--token" + "~" + value, true, true},
		{"named", "set token" + "~" + "= " + value, true, true},
		{"named", "set password" + "~" + ":" + "~" + value, true, true},
		{"headerLine", "SSH_KEY" + "~" + ": " + value, true, false},
		{"headerLine", "first line" + "~" + "SSH_KEY: " + value, false, true},
		{"headerLine", "first line" + "~" + "key: " + value, false, true},
		{"headerLine", "first line" + "~" + "signature: " + value, false, true},
	} {
		for _, set := range []struct {
			on bool
			m  map[string]string
		}{{c.atSpace, spaces}, {c.atBreak, breaks}} {
			if !set.on {
				continue
			}
			for escape, written := range set.m {
				unquoted := strings.ReplaceAll(c.text, "~", written)
				if got := String(unquoted); strings.Contains(got, value) {
					t.Fatalf("%s: String(%q) = %q: not hidden unquoted, so no case", c.rule, unquoted, got)
				}
				in := strings.ReplaceAll(c.text, "~", escape)
				if got := String(in); strings.Contains(got, value) || !strings.Contains(got, Marker) {
					t.Errorf("%s: String(%q) = %q, want the value hidden", c.rule, in, got)
				}
			}
		}
	}
	// Ordinary text keeps its shape: a word after Basic or Bearer, a flag
	// that names no secret, a name with no separator, a path.
	for _, s := range []string{
		`{"detail":"Basic\u0020authentication is off"}`,
		`{"detail":"Bearer\ttokens are short-lived"}`,
		`{"detail":"run with\n--verbose\tfor more"}`,
		`{"detail":"the token\nexpired, the password\twas not asked"}`,
		`open C:\temp\notes.txt: The system cannot find the file specified.`,
		"GET https://example.com/?q=token%20expired%0Atry%20again failed",
	} {
		if got := String(s); got != s {
			t.Errorf("changed:\n in  %q\n got %q", s, got)
		}
	}
}

// After Bearer or Basic, String and Text keep 0.7.8's rule, as they also
// decide whether a package or an integration's answer is refused: a word of
// letters under 16 is left. ErrorText hides every word there but the few
// diagnostics put there (schemeWords), whole and as written: "supported,"
// with its comma is no word of the list.
func TestSchemeWordsByCaller(t *testing.T) {
	for _, s := range []string{
		"Basic required", "Bearer unsupported", "Bearer rejected", "Bearer realm=\"api\"",
		"Bearer challenge failed", "Basic scheme is disabled", "Bearer header is missing",
		"Bearer expired", "Basic denied", "Bearer invalid", "Bearer expected",
		"Basic refused",
	} {
		for name, f := range map[string]func(string) string{
			"String": func(s string) string { return String(s) }, "Text": Text,
			"ErrorText": func(s string) string { return ErrorText(s) },
		} {
			if got := f(s); got != s {
				t.Errorf("%s(%q) = %q", name, s, got)
			}
		}
	}
	for _, c := range []struct{ in, errorText, other string }{
		{"Bearer protocol", "Bearer " + Marker, "Bearer protocol"},
		{"Bearer supported, Basic enabled", "Bearer supported, Basic enabled", "Bearer supported, Basic enabled"},
		{"Bearer s3cr3t", "Bearer " + Marker, "Bearer s3cr3t"},
		{"Bearer abcdefghijklmno", "Bearer " + Marker, "Bearer abcdefghijklmno"},
		{"Bearer FAKEtoken0123456789", "Bearer " + Marker, "Bearer " + Marker},
		// A no-break space after the scheme is a space.
		{"Bearer\u00a0FAKEtoken0123456789", "Bearer\u00a0" + Marker, "Bearer\u00a0" + Marker},
	} {
		if got := ErrorText(c.in); got != c.errorText {
			t.Errorf("ErrorText(%q) = %q, want %q", c.in, got, c.errorText)
		}
		if got := String(c.in); got != c.other {
			t.Errorf("String(%q) = %q, want %q", c.in, got, c.other)
		}
		if got := Text(c.in); got != c.other {
			t.Errorf("Text(%q) = %q, want %q", c.in, got, c.other)
		}
	}
}

// A challenge's parameters after the scheme stay in ErrorText: a small-letter
// name, "=" and a quoted string (RFC 6750's 401 answer). A credential that
// ends in "=" is base64's padding, and no quote follows it.
func TestSchemeKeepsAChallengesParameters(t *testing.T) {
	for _, s := range []string{
		`WWW-Authenticate: Bearer error="invalid_token", error_description="The access token expired"`,
		`Basic realm="api", charset="UTF-8"`,
		`Bearer scope="read write"`,
	} {
		if got := ErrorText(s); got != s {
			t.Errorf("ErrorText(%q) = %q", s, got)
		}
	}
	for _, s := range []string{"Basic dXNlcjpwYXNzd29yZA==", "Bearer abcdefgh= more", `Bearer FAKEtoken0123="x"`} {
		if got := ErrorText(s); !strings.Contains(got, Marker) {
			t.Errorf("ErrorText(%q) = %q", s, got)
		}
	}
}
