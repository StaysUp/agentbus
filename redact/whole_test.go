package redact

import "testing"

// After a secret name, the rest of its line is hidden, whatever the value's
// shape: any scheme word and the token after it, a JSON key's array or
// object, every pair of a cookie. The text before the name is kept.
func TestHidesWholeNamedValue(t *testing.T) {
	const s = "FAKEsecret0123456789"
	for _, c := range []struct {
		name, in, want string
	}{
		{"a Token scheme", "refused Authorization: Token " + s + " here", "refused Authorization: [hidden]"},
		{"an ApiKey scheme", "refused Authorization: ApiKey " + s + " here", "refused Authorization: [hidden]"},
		{"a Key scheme", "refused Authorization: Key " + s + " here", "refused Authorization: [hidden]"},
		{"Go's http.Header as JSON, X-Api-Key", `{"X-Api-Key":["` + s + `"]}`, `{"X-Api-Key":[hidden]`},
		{"Go's http.Header as JSON, password", `{"password":["` + s + `"]}`, `{"password":[hidden]`},
		{"a cookie's second pair", "sent Cookie: theme=dark; session=" + s + " and was refused", "sent Cookie: [hidden]"},

		{"a scheme on a header line", "Authorization: Digest username=\"u\", response=\"" + s + "\"", "Authorization: [hidden]"},
		{"a scheme before a quoted token", `refused Authorization: Token "` + s + `" here`, "refused Authorization: [hidden]"},
		{"Go's printed http.Header", "header map[Authorization:[Token " + s + "] Accept:[*/*]]", "header map[Authorization:[hidden]"},
		{"a JSON object under a secret key", `{"credentials":{"user":"u","key":"` + s + `"},"ok":true}`, `{"credentials":[hidden]`},
		{"a JSON array in raw JSON", `{\"password\":[\"` + s + `\"]}`, `{\"password\":[hidden]`},
		{"Set-Cookie, every attribute", "got Set-Cookie: id=" + s + "; Path=/; HttpOnly", "got Set-Cookie: [hidden]"},
		{"a cookie on its line", "Cookie: theme=dark; session=" + s, "Cookie: [hidden]"},
		{"a bracketed value cut short", `{"password":["` + s, `{"password":[hidden]`},
		// CodeRabbit, 2026-12-04: a quoted cookie ends at its quote.
		{"a cookie in a JSON string", `{"Cookie":"theme=dark; session=` + s + `","ok":true}`, `{"Cookie":[hidden]`},
	} {
		got := String(c.in)
		if got != c.want {
			t.Errorf("%s:\n in   %q\n got  %q\n want %q", c.name, c.in, got, c.want)
		}
		if again := String(got); again != got {
			t.Errorf("%s: a second pass changed %q to %q", c.name, got, again)
		}
	}
}

// A value with no name around it is still known only by its prefix, and text
// with no secret name is left alone.
func TestWholeValueLeavesOtherText(t *testing.T) {
	for _, s := range []string{
		"theme=dark; lang=en",
		`{"user":["alice"],"accept":["*/*"]}`,
		"Accept: text/plain",
		"max_tokens=4096 and input_tokens: 5",
	} {
		if got := String(s); got != s {
			t.Errorf("changed:\n in  %q\n got %q", s, got)
		}
	}
}

// The public reports on redaction (issues #237, #246, PR #229): a URL whose
// user name holds an @, five token prefixes, and PEM private keys.
func TestHidesPublicShapes(t *testing.T) {
	for _, c := range []struct {
		name, in, want string
	}{
		{"#246 user with an @", "connect http://jdoe@corp.example:FAKEpassw0rd0123@proxy.example:3128 refused",
			"connect http://jdoe@corp.example:[hidden]@proxy.example:3128 refused"},
		{"#246 git URL", "fatal: unable to access 'https://jdoe@corp.example:FAKEpassw0rd0123@git.example/r.git/': x",
			"fatal: unable to access 'https://jdoe@corp.example:[hidden]@git.example/r.git/': x"},
		{"#246 postgres", "no such host postgres://user@tenant:FAKEpassw0rd0123@db:5432/app",
			"no such host postgres://user@tenant:[hidden]@db:5432/app"},
		{"#246 an @ in the password too", "connect postgres://alice:first@second0123@db.example/app refused",
			"connect postgres://alice:[hidden]@db.example/app refused"},
		{"#237 GitLab", "remote: HTTP Basic: Access denied for glpat-FAKEfake0123456789Abcd",
			"remote: HTTP Basic: Access denied for [hidden]"},
		{"#237 Hugging Face", "401 Client Error: Invalid token hf_FAKEfake0123456789FAKEfake0123456789",
			"401 Client Error: Invalid token [hidden]"},
		{"#237 npm", "npm ERR! 401 Unauthorized - token npm_FAKEfake0123456789FAKEfake0123456789ab expired",
			"npm ERR! 401 Unauthorized - token [hidden] expired"},
		{"#237 Slack", "slack: invalid_auth for xoxb-1234567890-1234567890123-FAKEfake0123456789",
			"slack: invalid_auth for [hidden]"},
		{"#237 Stripe", "Invalid API Key provided: sk_live_FAKEfake0123456789FAKEfake",
			"Invalid API Key provided: [hidden]"},
		{"#237 Stripe restricted", "key rk_test_FAKEfake0123456789FAKE refused", "key [hidden] refused"},
		{"#229 whole key", "SyntaxError at 0: -----BEGIN PRIVATE KEY-----\nMIIEFAKE\nFAKEtail==\n-----END PRIVATE KEY-----\n    at JSON.parse",
			"SyntaxError at 0: [hidden]\n    at JSON.parse"},
		{"#229 key in JSON escapes", `{"key":"-----BEGIN RSA PRIVATE KEY-----\nMIIEFAKE\n-----END RSA PRIVATE KEY-----"} bad`,
			`{"key":"[hidden]"} bad`},
		{"#229 cut before its END", "load key: -----BEGIN OPENSSH PRIVATE KEY----- b3BlbnNzaC1rZXktdjEAAAAABFAKE (cut)",
			"load key: [hidden]"},
		{"#229 BEGIN cut", "MIIEvQIB\nFAKEtail0123==\n-----END EC PRIVATE KEY-----\nError: could not load the key",
			"[hidden]\nError: could not load the key"},
		{"#229 PGP block", "-----BEGIN PGP PRIVATE KEY BLOCK-----\nFAKE\n-----END PGP PRIVATE KEY BLOCK----- done",
			"[hidden] done"},
	} {
		got := String(c.in)
		if got != c.want {
			t.Errorf("%s:\n in   %q\n got  %q\n want %q", c.name, c.in, got, c.want)
		}
		if again := String(got); again != got {
			t.Errorf("%s: a second pass changed %q to %q", c.name, got, again)
		}
	}
	for _, s := range []string{
		"https://host:8443/a@b", "https://host:8443?x=a@b", "ssh://git@github.com:22/org/repo.git",
		"hf_hub_download failed", "npm_config_cache is unset",
		"-----BEGIN CERTIFICATE-----\nMIIFAKE\n-----END CERTIFICATE-----",
		"-----BEGIN PUBLIC KEY-----\nMIIFAKE\n-----END PUBLIC KEY-----",
	} {
		if got := String(s); got != s {
			t.Errorf("changed:\n in  %q\n got %q", s, got)
		}
	}
}

// Review findings on the named rule.
func TestNamedReviewShapes(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`{\"password\":[\"prefix]FAKEsuffix012345\"]}`, `{\"password\":[hidden]`},
		{`{\"password\":[\"a\\\"]FAKEsuffix012345\"]}`, `{\"password\":[hidden]`},
		{`got Authorization: Token-v2 FAKEsample012345`, `got Authorization: [hidden]`},
		{`got authorization=Bearer.v1 FAKEsample012345 end`, `got authorization=[hidden]`},
		// A secret name hides the rest of its line: no reading of the
		// value's shape decides where the secret ends.
		{`password=example was rejected`, `password=[hidden]`},
		{`got token: hunter22 then more`, `got token: [hidden]`},
		{`got Authorization: Digest username="u", response="FAKEresponse012345"`, `got Authorization: [hidden]`},
		{`got password: ['prefix]FAKEsuffix012345'] here`, `got password: [hidden]`},
		{`got password="FAKEprefix tail012345`, `got password=[hidden]`},
		{`got password=p!2 here`, `got password=[hidden]`},
		{`got authorization=FAKEsample012345 was rejected`, `got authorization=[hidden]`},
		{"got password: x\nnext line stays", "got password: [hidden]"},
		// Codex re-look: a bracket is not read; it hides to the end of the
		// text. A flag hides the rest of its line, as a name does.
		{"error: headers map[Authorization:[Token prefix}\nFAKEsuffix012345]]", "error: headers map[Authorization:[hidden]"},
		{"error: {\\\"password\\\":[\\u0022]\\u0022,\n\\u0022FAKEsuffix012345\\u0022]}", "error: {\\\"password\\\":[hidden]"},
		{"error: --token :[\"FAKEsample012345\"]", "error: --token [hidden]"},
		{"run --password \"two words\" failed\nnext", "run --password [hidden]"},
		// Codex re-looks: a value over several lines; a header line's
		// bracket; a compound name in a line; a cut key after a whole one.
		{"error: --password \"FAKEfirst012345\nFAKEtail012345\" rejected", "error: --password [hidden]"},
		{"error: password=\"FAKEfirst012345\nFAKEtail012345\" rejected", "error: password=[hidden]"},
		{"X-Session-Key: [\nFAKEsample012345\n]", "X-Session-Key: [hidden]"},
		{"error: Ocp-Apim-Subscription-Key: FAKEsample012345", "error: Ocp-Apim-Subscription-Key: [hidden]"},
		{"-----BEGIN PRIVATE KEY-----\nFAKEfirst\n-----END PRIVATE KEY-----\nFAKEsecond\n-----END PRIVATE KEY-----", "[hidden]"},
		{"-----BEGIN CERTIFICATE-----\nMIIC\n-----END CERTIFICATE-----\nFAKEsecond\n-----END EC PRIVATE KEY-----\nok", "-----BEGIN CERTIFICATE-----\nMIIC\n-----END CERTIFICATE-----[hidden]\nok"},
		{"duplicate key value violates unique constraint", "duplicate key value violates unique constraint"},
		{"max_tokens=4096 too large", "max_tokens=4096 too large"},
		{"{\"password\"\n: \"FAKEsample012345\"}", "{\"password\"\n: [hidden]"},
		{"{\"Ocp-Apim-Subscription-Key\"\n: \"FAKEsample012345\"}", "{\"Ocp-Apim-Subscription-Key\"\n: [hidden]"},
		{"error: --password\nFAKEsample012345", "error: --password\n[hidden]"},
		{"error: --token \nFAKEsample012345", "error: --token \n[hidden]"},
		{"error: unexpected_token: expected } at position 42", "error: unexpected_token: [hidden]"},
		{"error: foreign_key: insert violates constraint fk_users", "error: foreign_key: insert violates constraint fk_users"},
		// A signing, encryption, master or session key is a credential by
		// its name, as a private key is; other *_key names stay code's.
		{"error: signing_key=FAKEsample012345 rejected", "error: signing_key=[hidden]"},
		{"error: SIGNING_KEY=FAKEsample012345 rejected", "error: SIGNING_KEY=[hidden]"},
		{`{"encryption_key":"FAKEsample012345"}`, `{"encryption_key":[hidden]`},
		{"error: master_key: FAKEsample012345 rejected", "error: master_key: [hidden]"},
		{"error: session_key=FAKEsample012345 rejected", "error: session_key=[hidden]"},
		{"run --signing-key FAKEsample012345 failed", "run --signing-key [hidden]"},
		{"run --encryption-key FAKEsample012345 failed", "run --encryption-key [hidden]"},
		{"error: my_signing_key=FAKEsample012345 rejected", "error: my_signing_key=[hidden]"},
		{"error: designing_key=42 rejected", "error: designing_key=42 rejected"},
		{"error: mySigningKey=FAKEsample012345 rejected", "error: mySigningKey=[hidden]"},
		{"error: serviceSessionKey: FAKEsample012345 rejected", "error: serviceSessionKey: [hidden]"},
		{"run --signingkey FAKEsample012345 failed", "run --signingkey [hidden]"},
		{"run --encryptionkey FAKEsample012345 failed", "run --encryptionkey [hidden]"},
		{"run --masterkey FAKEsample012345 failed", "run --masterkey [hidden]"},
		{"run --sessionkey FAKEsample012345 failed", "run --sessionkey [hidden]"},
		{"run --mySigningKey FAKEsample012345 failed", "run --mySigningKey [hidden]"},
		{"run --serviceEncryptionKey FAKEsample012345 failed", "run --serviceEncryptionKey [hidden]"},
		{"run --appMasterKey FAKEsample012345 failed", "run --appMasterKey [hidden]"},
		{"run --serviceSessionKey FAKEsample012345 failed", "run --serviceSessionKey [hidden]"},
		{"run --designing_key 42 failed", "run --designing_key 42 failed"},
		{"run --foreign_key 42 failed", "run --foreign_key 42 failed"},
		// Codex re-look: a value that only starts with the marker is not
		// hidden already; a part hidden across lines carries the line on.
		{"error: headers map[Authorization:[hidden]prefix\nFAKEsample012345]]", "error: headers map[Authorization:[hidden]"},
		{"error: --token [hidden]prefix\nFAKEsample012345]", "error: --token [hidden]"},
		{"error: password: -----BEGIN PRIVATE KEY-----\nFAKEsample012345\n-----END PRIVATE KEY----- refused", "error: password: [hidden]"},
		{"error: --token -----BEGIN PRIVATE KEY-----\nFAKEsample012345\n-----END PRIVATE KEY----- refused\nnext", "error: --token [hidden]"},
		{"Authorization: -----BEGIN PRIVATE KEY-----\nFAKE\n-----END PRIVATE KEY----- x\nnext", "Authorization: [hidden]"},
		{"got \"password\": [\n  \"FAKEa\",\n  \"FAKEb\"\n]\nnext", "got \"password\": [hidden]"},
	} {
		got := String(c.in)
		if got != c.want {
			t.Errorf("String(%q)\n got  %q\n want %q", c.in, got, c.want)
		}
		if again := String(got); again != got {
			t.Errorf("String(%q): a second pass changed %q to %q", c.in, got, again)
		}
	}
}
