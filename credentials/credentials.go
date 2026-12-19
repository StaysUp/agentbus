// Package credentials is where control's gateway gets the credential it adds
// to a runner's model call. Runners hold no secrets: an agent on a runner
// gets a placeholder (its turn's stand-in), and control swaps the real
// credential in on the way out (jobs/relay.go).
//
// Where a credential comes from is a plug (Source), one per kind of access:
// an API key read from control's environment by its variable's name, or one
// set in Settings and kept in control's data folder (keys.go). A plan turn
// (access subscription) gets none: since 0.6.11 it uses its tool's own login
// on its machine, and control holds no personal login. A provider with no
// key (a local model endpoint) also gets none, and its plug (LocalKey) only
// says whether its turns can start. A credential's value is never logged,
// printed, put in an event or in an error.
//
// It imports nothing of the module, so control and its command may use it.
package credentials

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
)

// Access kinds, as harness names them. Kept as strings here so this package
// imports nothing.
const (
	AccessSubscription = "subscription"
	AccessOpenRouter   = "openrouter"
	AccessAPI          = "api" // the vendor's own API key, set in Settings (APIKeys)
)

// Need is what one model call needs a credential for: the access its agent
// uses, its harness, and for an API key the name of the variable that holds
// it.
type Need struct {
	Access  string
	Harness string
	KeyEnv  string
}

// Cred is what control adds to one model call: the bearer token, and the
// other headers the sign-in needs, such as the ChatGPT account of codex's
// sign-in.
type Cred struct {
	Token string
	// Header names the header Token goes in, as it is, such as X-Api-Key
	// for Anthropic's API. Empty: Authorization, as "Bearer <Token>".
	Header  string
	Headers map[string]string
}

// Source gives the credential for a need. A credential that cannot be given
// is a *Missing, whose text says what to do and never quotes a value.
type Source interface {
	Credential(n Need) (Cred, error)
}

// Missing says why no credential could be given, in fixed wording.
type Missing struct{ Why string }

func (m *Missing) Error() string { return m.Why }

// Plug is the sources by access kind: the one place that says where each
// kind's credential comes from.
type Plug map[string]Source

// Credential asks the source of n's access.
func (p Plug) Credential(n Need) (Cred, error) {
	s, ok := p[n.Access]
	if !ok {
		return Cred{}, &Missing{Why: "control adds no credential for access " + n.Access}
	}
	return s.Credential(n)
}

// Readier is a Source that can say, without fetching or renewing anything,
// why a need's credential cannot be given now.
type Readier interface {
	Ready(n Need) string
}

// Ready says why n's credential cannot be given now, or "": for a turn
// that is about to start, so it is refused in plain words before its agent
// sends a call. A source that cannot tell says "".
func (p Plug) Ready(n Need) string {
	s, ok := p[n.Access]
	if !ok {
		return "control adds no credential for access " + n.Access
	}
	if r, ok := s.(Readier); ok {
		return r.Ready(n)
	}
	return ""
}

// Ready: as Credential, which reads only the environment.
func (e Env) Ready(n Need) string {
	if _, err := e.Credential(n); err != nil {
		return err.Error()
	}
	return ""
}

// Env reads an API key from control's environment, by the name the agent
// gives (its key_env).
type Env struct {
	Getenv func(string) string
}

// Credential reads the variable n.KeyEnv.
func (e Env) Credential(n Need) (Cred, error) {
	if !EnvNameOK(n.KeyEnv) {
		return Cred{}, &Missing{Why: "the agent names no usable variable for its key"}
	}
	v := e.Getenv(n.KeyEnv)
	if v == "" {
		return Cred{}, &Missing{Why: "the agent's key is read from " + n.KeyEnv + ", which is not set where control runs; set it and restart agentbus"}
	}
	return Cred{Token: v}, nil
}

// LocalNotSet is the fixed refusal of a turn on a local model's agent while
// the endpoint is not set where control runs.
const LocalNotSet = "the local model's endpoint is not set; set AGENTBUS_LOCAL_MODEL_URL where control runs and restart agentbus"

// LocalKey is the source of a provider that takes no credential: a local
// model endpoint (AGENTBUS_LOCAL_MODEL_URL), such as Ollama's or LM Studio's
// OpenAI-compatible API. Its calls carry no credential: control's relay
// strips the agent's stand-in and writes none (jobs/relay.go), so no key is
// ever read. It is no key of Settings: it is not among KeyNames. URL is the
// endpoint, nil while the variable is not set: turns on it are then refused
// at start with LocalNotSet.
type LocalKey struct {
	URL *url.URL
}

// Credential is never asked of a keyless relay's calls (jobs/relay.go
// answers them without reading); it refuses, as LocalKey says.
func (k LocalKey) Credential(Need) (Cred, error) {
	if k.URL == nil {
		return Cred{}, &Missing{Why: LocalNotSet}
	}
	return Cred{}, &Missing{Why: "the local model takes no credential"}
}

// Ready says why a turn on it cannot start now: the endpoint is not set.
func (k LocalKey) Ready(Need) string {
	if k.URL == nil {
		return LocalNotSet
	}
	return ""
}

// LocalEndpointHash returns a one-way digest of a normalized local model
// endpoint URL so a queued turn can be pinned to the endpoint it was
// submitted against without storing the endpoint address in the record.
func LocalEndpointHash(raw string) string {
	if raw == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// EnvNameOK says name is an environment variable's name: A-Z, 0-9 and _,
// not starting with a digit.
func EnvNameOK(name string) bool {
	if name == "" || len(name) > 128 || (name[0] >= '0' && name[0] <= '9') {
		return false
	}
	return strings.Trim(name, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_") == ""
}

// ErrNotConnected is a key no one set yet.
var ErrNotConnected = errors.New("credentials: not set")
