// Package credentials is where control's gateway gets the credential it adds
// to a runner's model call. Runners hold no secrets: an agent on a runner
// gets a placeholder (its turn's stand-in), and control's relay sends the
// call with the real key in its place (jobs/relay.go).
//
// Every key is a secret of control's secret store (secrets.go): a model key
// is the secret model/<name> (ModelKey), set with PUT /api/v0/secrets. The
// relay never reads it: the store sends the call with it (Call). A plan turn
// (access subscription) gets none: since 0.6.11 it uses its tool's own login
// on its machine, and control holds no personal login. A credential's value
// is never logged, printed, put in an event or in an error.
//
// It imports nothing of the module but redact, so control and its command
// may use it.
package credentials

// Access kinds, as harness names them. Kept as strings here so this package
// imports nothing.
const (
	AccessSubscription = "subscription"
	AccessOpenRouter   = "openrouter"
	AccessAPI          = "api" // the vendor's own API key, the secret model/<name>
)

// Missing says why a secret could not be used, in fixed wording.
type Missing struct{ Why string }

func (m *Missing) Error() string { return m.Why }
