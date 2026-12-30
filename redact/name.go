package redact

import "strings"

// secretWords are the last word of a name that carries a credential: an
// environment variable (OPENAI_API_KEY, ANTHROPIC_AUTH_TOKEN), a header
// (X-Api-Key, Ocp-Apim-Subscription-Key, Proxy-Authorization, Cookie) or a
// query parameter (Google's ?key=).
var secretWords = map[string]bool{
	"key": true, "apikey": true, "token": true, "secret": true, "password": true, "passwd": true,
	"passphrase": true, "authorization": true, "credential": true, "cookie": true, "signature": true,
	"accountkey": true, // Azure's AccountKey, one word (#233)
}

// SecretName says a name carries a credential: its last word, split at - and
// _, is a secret word. Only the last word counts, so GIT_AUTHOR_NAME (a
// person's name), SSH_AUTH_SOCK (a path), API_KEY_FILE and
// X-Auth-Request-Redirect (a URL) do not: their values would hide ordinary
// text wherever it appears. Nor does a name ending in "credentials", which
// names a file of them (GOOGLE_APPLICATION_CREDENTIALS is a path).
func SecretName(name string) bool {
	words := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return r == '-' || r == '_' })
	return len(words) > 0 && secretWords[words[len(words)-1]]
}
