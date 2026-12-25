package api

// API keys (0.6.15, his call 2026-12-09). Every key has a name and a policy:
// its own narrowing of the key above it (0.7.3, DESIGN_policy.md, section 6),
// changed with PATCH and the version it was read at. A key's value is shown
// once, in the reply that makes it; control keeps only its SHA-256
// (queue/keys.go). It works until revoked. Any key may be revoked, the first
// and the last included, so a leaked key can always be shut off: agentbus open
// on the machine is the way back in (signin.go, fromMachine), and no key is
// needed for it. The person's first key is made at setup, or on an upgrade is
// the token the data folder kept before (cmd/agentbus, firstKey); it is the
// root key. Where a person keeps a key is theirs; AgentBus never asks.
//
// One function makes every key a request asks for (makeKey): POST /api/v0/keys,
// a sign-in code's trade and a key a turn makes. An agent's own key is made with
// the agent (POST /api/v0/agents) and never here. A new key starts with every line of the key that makes it, and its policy only narrows.
// made_by names that key, and every request is decided
// up the whole chain (policy.Decide), so nothing made from a key is wider than
// it. Making and changing a key also refuse a line the keys above do not
// cover (policy.Covered), so what a key shows is what it can do.
//
// Revoking a key only marks it. It and every key made below it are refused
// from their next use (queue/live.go). Turns that run finish, with the lines
// they started with, and requests in flight end by themselves.
//
// The record names the person through the key on what it does, from
// control's table and never from the request: by on an apply, a discard, an
// update or a close; from on the turns it starts (control binds the key to
// the turn's events, jobs/record.go); key.created, key.updated and
// key.revoked, each due with its write (queue/due.go); and one
// service.log line per call (NoteCaller). A key's value and every header
// stay out of all of them.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/tokenshape"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/redact"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// KeyStore keeps the person's API keys by hash. Control's is its queue
// (queue/keys.go).
type KeyStore interface {
	CreateKeyBy(team, name string, signIn bool, spec policy.Spec, madeBy, keyHash string, actor json.RawMessage, now time.Time) (queue.Key, *queue.Key, error)
	// SettleDue gives what the store owes the record: each key's making,
	// change and end, marked in the write that did it (jobs.RecordDue).
	SettleDue(page int, write func(queue.Due) error, aside func(queue.Due)) (int, error)
	KeyByHash(keyHash string) (queue.Key, error)
	Keys(team string) ([]queue.Key, error)
	// Key is one live key by its id, with its chain.
	Key(team, id string) (queue.Key, error)
	// KeyName is a key's name, a revoked one's too.
	KeyName(team, id string) (string, error)
	// UpdateKey changes a key's policy, from the version it was read at,
	// asked by by, a key or a turn (queue.UpdateKey).
	UpdateKey(team, id, by string, version int, spec policy.Spec, actor json.RawMessage, now time.Time) (queue.Key, error)
	// MadeBelow is what a revoke of a key would end (queue.MadeBelow).
	MadeBelow(team, id string) ([]queue.Key, []queue.On, error)
	// OpenWork is a key's turns not over yet, and their ons, a revoked key's
	// too (queue.OpenWork).
	OpenWork(team, id string) (turns []queue.Job, ons []queue.On, found bool, err error)
	RevokeKey(team, id string, now time.Time) (queue.Key, error)
	RevokeKeyBy(team, id, by string, actor json.RawMessage, now time.Time) (queue.Key, error)
	KeyUsed(id string, now time.Time) error
	// Live is the one answer to whether a key is live: every key above it is
	// (queue.Live). KeyByHash and CreateKeyBy ask it inside.
	Live(team, ref string) error
	// Chain is ref's policy chain, read by the same walk as Live, and its
	// error (queue.Chain): the door reads a turn's chain with it.
	Chain(team, ref string) ([]policy.Link, error)
	// WithLive runs fn while holding the key store's write lock, only if
	// ref is live (queue.WithLive), so a write outside the queue cannot
	// land after a revocation commits.
	WithLive(team, ref string, fn func() error) error
}

// HashOf is the hex SHA-256 of a key: all control keeps of it.
func HashOf(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// NewKey is a new API key: abp_ and 64 hex digits.
func NewKey() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", errors.New("the key could not be made")
	}
	return tokenshape.PersonTokenPrefix + hex.EncodeToString(b), nil
}

// Fixed wording.
const (
	noKeysHere = "this service keeps no keys: it is not control"
	// keyNotMade: the record could not be written, so the key was not made.
	keyNotMade = "the key was not made: the record could not be written"
	// keyRevokedNotRecorded: the key is revoked, its record is missing.
	keyRevokedNotRecorded = "the key is revoked, but the record could not be written"
	// keyChangedNotRecorded: the policy is changed, its record is missing.
	keyChangedNotRecorded = "the key's policy is changed, but the record could not be written"
	// badKeyBody: POST /api/v0/keys's body is not one of its shapes.
	badKeyBody = "the body must be {\"name\": \"...\"}, with optionally a policy {\"allow\": [...], \"forbid\": [...]}"
	// badKeyPatch: PATCH /api/v0/keys/{id}'s body is not its shape.
	badKeyPatch = "the body must be {\"version\": n, \"policy\": {...}}: the version the key was read at, and its whole new policy"
	noKey       = "no such key, or it is revoked"
)

// KeyRequest is POST /api/v0/keys's body, for the description. The body is
// read as keyBody, its policy as a tree (policy.SpecOf), never decoded: a
// decoded empty on would read as any object.
type KeyRequest struct {
	Name   string       `json:"name" doc:"What the key is for, such as deploy script: 1 to 64 letters, digits, spaces, commas, dots, dashes or underscores, not starting with the word cockpit, which the cockpit's sign-in keys use. The record and the service log name it on everything done with it."`
	Policy *policy.Spec `json:"policy,omitempty" doc:"What the key narrows of the key that makes it: allow and forbid, such as {\"allow\": [{\"action\": \"read\"}]}. Absent: nothing, so it may do all its maker may."`
}

type keyBody struct {
	Name   string          `json:"name"`
	Policy json.RawMessage `json:"policy"`
}

// KeyPatch is PATCH /api/v0/keys/{id}'s body, for the description.
type KeyPatch struct {
	Version int         `json:"version" doc:"The version the key's policy was read at. Another one in force answers 409 with it."`
	Policy  policy.Spec `json:"policy" doc:"The key's whole new policy, in place of the one it holds."`
}

type keyPatchBody struct {
	Version *int            `json:"version"`
	Policy  json.RawMessage `json:"policy"`
}

// KeyView is a key as GET /api/v0/keys/{id} answers it.
type KeyView struct {
	queue.Key
	Inherits []string `json:"inherits" doc:"The keys above it, the nearest first, the root key last. Each must let a request pass."`
	Warnings []string `json:"warnings,omitempty" doc:"On the reply to a change: what in its policy matches nothing now, such as a line that names an agent that does not exist yet, or is not applied in this release. The policy is kept as sent."`
}

// MadeKey is POST /api/v0/keys's reply: the key, and its value this once.
type MadeKey struct {
	KeyView
	Key string `json:"key" doc:"The key, shown this once: send it as the bearer token. Control keeps only its hash, so it cannot be shown again. Keep it where you keep secrets: a password manager, the Keychain, an environment variable or a 0600 file."`
}

// KeyList is GET /api/v0/keys's reply.
type KeyList struct {
	Keys []KeyView `json:"keys" doc:"The keys not revoked, oldest first, those the caller's policy may read. Never a value or a hash."`
}

// KeyMade is GET /api/v0/keys/{id}/made's reply: two groups, kept apart.
type KeyMade struct {
	Ends   KeyEnds   `json:"ends" doc:"What a revoke of the key ends: each is refused from its next use. Empty for a key already revoked."`
	GoesOn KeyGoesOn `json:"goes_on" doc:"The work the record names this key on that is not over, which a revoke does not stop: stop each yourself after a leak. A key below it has its own: read it by that key's id."`
}

// KeyEnds is what a revoke of a key ends.
type KeyEnds struct {
	Keys   []KeyView  `json:"keys" doc:"The API keys below it, at any depth, oldest first."`
	Agents []KeyAgent `json:"agents" doc:"The agents whose own key is it or below it, oldest first: each takes no new turn, and its homes go."`
	Ons    []OnView   `json:"ons" doc:"The ons it, a key below it, or a turn that acts with one of them registered."`
}

// KeyAgent is an agent a revoke of a key ends.
type KeyAgent struct {
	ID    ids.AgentID `json:"id" doc:"The agent's id, or a harness's name for a turn that names no saved agent."`
	Name  string      `json:"name" doc:"Its name."`
	KeyID string      `json:"key_id" doc:"Its own key."`
}

// KeyGoesOn is the work a revoke of a key does not stop.
type KeyGoesOn struct {
	Turns []OpenTurn `json:"turns" doc:"The turns asked for with the key that run or wait, oldest first. POST /api/v0/turns/{id}/stop stops one."`
	Ons   []OnView   `json:"ons" doc:"The ons those turns registered, but those in ends. DELETE /api/v0/ons/{id} removes one."`
}

// OpenTurn is a turn that is not over, in short.
type OpenTurn struct {
	ID      string      `json:"id" doc:"The turn's id."`
	Session string      `json:"session" doc:"Its session."`
	Agent   ids.AgentID `json:"agent,omitempty" doc:"The saved agent it runs on. Absent for a turn on none."`
	State   string      `json:"state" doc:"Its state, as GET /api/v0/turns/{id} says it: submitted while it waits, working, or waiting-for-approval. Never completed, failed or canceled: those are over."`
	Asked   time.Time   `json:"asked" doc:"When it was asked for."`
}

// KeyStale is the 409 for a change that names a version no longer in force.
type KeyStale struct {
	Error   string `json:"error"`
	Version int    `json:"version" doc:"The version in force. Read the key again and send your change with this one."`
}

var noKeys = fail(http.StatusServiceUnavailable, "This service keeps no keys: it is not control.")

// keyReadDoc is what every read of a key says of the reply.
const keyReadDoc = "Its own policy, the version of it, the key above it (made_by) and every key above that (inherits): name, when made and when last used (to the minute). Never a value or a hash. "

var apiKeyRoutes = []route{
	{method: "POST", path: "/api/v0/keys", op: "createKey", level: policy.Permissions, in: inNone, res: policy.KeyType,
		at:      atNothing,
		tag:     "API keys",
		summary: "Create an API key",
		doc: "Make an API key. It starts with everything the key that makes it may do, and policy only takes away: allow absent keeps every line of its maker, allow present keeps only those, allow [] keeps none, and forbid takes away. made_by is the key this was sent with; for a key an agent's turn makes, that agent's own key (by_turn then names the turn); and for one a cockpit sign-in makes, the key that made the sign-in. A key made by a turn keeps working after that turn ends. Every request with the new key must pass every key up that chain too, so narrowing a key above narrows it, and revoking one ends it. " +
			"A new allow line must be covered by the lines of every key above it that has an allow list, read as text: the same action or its level, and the same object or a pattern that takes it. One that is not is refused with 403, naming the key that does not cover it. A line may name an agent, a session or a key that does not exist yet: it is kept, warnings says so, and it matches nothing until there is one. " +
			"The reply holds the key's value this once; control keeps only its hash. Every call made with it is recorded under its name: by on what it applies, discards, updates or closes, key_name in from on the turns it starts, a key.created event with its policy, and a line in the service log. Its value never is. " +
			"The caller's policy must allow createKey on Key::<name>. If the record cannot be written the key is not made: 500. An agent's own key is made with the agent (POST /api/v0/agents), never here.",
		body: KeyRequest{},
		replies: []reply{ok(201, MadeKey{}, "Made. key is its value, this once."), badRequest,
			fail(403, "The caller's policy refuses createKey, or a key above the new one does not cover a line of its policy: rule names it. Or the caller is a turn whose agent's key has ended: error names the key."),
			fail(409, "There are too many keys: 200 keys work. Revoke one first; a key below a revoked key counts for nothing."), noKeys, storeFailed},
		serve: plain((*API).createKey)},
	{method: "GET", path: "/api/v0/keys", op: "listKeys", level: policy.Permissions, in: inNone, res: policy.KeyType,
		at:      atNothing,
		tag:     "API keys",
		summary: "List API keys",
		doc: "The keys not revoked, those the caller's policy may read. " + keyReadDoc +
			"The cockpit's sign-ins are here too, named after the browser and the day (cockpit, Chrome, Dec 9): each one-time sign-in link makes one, and past 10 of them the one used longest ago is revoked. " +
			"So is each agent's own key: agent names the agent. It has no value, so nothing can be sent with it; the agent's turns act with it. " +
			"The caller's policy must allow listKeys, an action at permissions.",
		replies: []reply{ok(200, KeyList{}, "The keys."), fail(403, "The caller's policy refuses listKeys: rule names the line."), noKeys, storeFailed},
		serve:   plain((*API).listKeys)},
	{method: "GET", path: "/api/v0/keys/me", op: "getOwnKey", action: "getKey", always: true, level: policy.Permissions, in: inNone, res: policy.KeyType,
		at:      atNothing,
		tag:     "API keys",
		summary: "Get the calling key",
		doc:     "The key this was sent with, or, for an agent's turn, the key it acts with, as it is now; the turn itself keeps the lines it started with. " + keyReadDoc + "Always allowed, whatever the caller's policy says.",
		replies: []reply{ok(200, KeyView{}, "The key."), fail(404, "The turn acts with no key."), noKeys, storeFailed},
		serve:   plain((*API).getOwnKey)},
	{method: "GET", path: "/api/v0/keys/{id}", op: "getKey", level: policy.Permissions, in: inNone, res: policy.KeyType,
		at:      atNothing,
		idDoc:   "An API key's id (key_ and 16 hex digits), from GET /api/v0/keys.",
		tag:     "API keys",
		summary: "Get an API key",
		doc:     "One key. " + keyReadDoc + "Send its version with a change (PATCH /api/v0/keys/{id}).",
		replies: []reply{ok(200, KeyView{}, "The key."), fail(404, "No such key, or it is revoked."), noKeys, storeFailed},
		serve:   (*API).getKey},
	{method: "GET", path: "/api/v0/keys/{id}/made", op: "getKeyMade", action: "getKey", level: policy.Permissions, in: inNone, res: policy.KeyType,
		at:      atNothing,
		idDoc:   "An API key's id (key_ and 16 hex digits), from GET /api/v0/keys.",
		tag:     "API keys",
		summary: "List what a key made",
		doc: "What a revoke of the key would end, and apart from it, what it would not. ends holds the keys and the agents below it, and the ons they registered. goes_on holds the turns the record names this key on that run or wait, and the ons those turns registered: what to stop yourself after a leak. " +
			"Reading it stops nothing. It answers for a revoked key too. An item the caller's policy may not read is left out. Decided as getKey on the key.",
		replies: []reply{ok(200, KeyMade{}, "What it made, in two groups."), fail(404, "No such key."), noKeys, storeFailed},
		serve:   (*API).getKeyMade},
	{method: "PATCH", path: "/api/v0/keys/{id}", op: "updateKey", level: policy.Permissions, in: inNone, res: policy.KeyType,
		at:      atNothing,
		idDoc:   "An API key's id (key_ and 16 hex digits), from GET /api/v0/keys.",
		tag:     "API keys",
		summary: "Change a key's policy",
		doc: "Replace a key's policy, whole, from the version it was read at. A key may only narrow itself: its forbids stay, and nothing new is allowed. A key above it may set any policy that the keys above the changed one cover, so it can give back what it took away. The root key alone changes its own, as it likes. No other key changes it. " +
			"A cockpit sign-in's key (signin) takes no policy, whoever asks: it only holds the key above it in a browser, so the change is refused with 400, which names the key to change. " +
			"It applies to the next request of the key and of every key below it, and to a turn when it next starts: a running turn keeps the lines it started with. " +
			"The caller's policy must allow updateKey on the key. A key.updated event keeps the new policy, its version and who changed it.",
		body: KeyPatch{},
		replies: []reply{ok(200, KeyView{}, "Changed: the key, with its new version."), badRequest,
			fail(403, "The caller's policy refuses updateKey, the key asks for more than it holds, the caller is not above the key, or a key above does not cover a line: rule says which."),
			fail(404, "No such key, or it is revoked."), ok(409, KeyStale{}, "The key's policy changed since: version is the one in force."), noKeys, storeFailed},
		serve: (*API).updateKey},
	{method: "DELETE", path: "/api/v0/keys/{id}", op: "revokeKey", level: policy.Permissions, in: inNone, res: policy.KeyType,
		at:      atNothing,
		idDoc:   "An API key's id (key_ and 16 hex digits), from GET /api/v0/keys.",
		tag:     "API keys",
		summary: "Revoke an API key",
		doc: "Revoke a key: it is refused from its next use, with 401, and so is every key made below it, at any depth (made_by). A sign-in code it made trades for nothing. Revoking an agent's own key ends the agent: it takes no new turn, and its homes are removed from its machines once no turn of it is left. " +
			"A built-in agent's key, one whose agent is a harness's name such as claude, can be revoked too: then no turn names that harness by itself. Only a new root key brings it back, which agentbus open makes once the root key was revoked; or save an agent on that harness and name it. " +
			"Turns that run finish, and their own calls keep working until they end; stop one with POST /api/v0/turns/{id}/stop. An event stream open with the key, or with one below it, closes before the next event it would send, or at its next ping. " +
			"A turn acts with its agent's key alone. The key that asked for it was checked when it asked, so revoking that one stops no turn: those it asked for run, and those that wait start. " +
			"A new turn is refused with 403, which names the ended key, when its agent's key has ended, or the key of the agent whose turn asks. So is a folder job that turn asks for, such as an apply, a discard or a preview. A turn that still waits when its agent's key ends is cancelled, with reason revoked, when a runner would take it. " +
			"A key may revoke itself. What was done stays in the record under each key's name, and one key.revoked event says who revoked this key. " +
			"Any key may be revoked, the one sending this, the last one and the root key included, so a leaked key can always be shut off. The root key is the first one, and made_by leads every other key to it: revoking it ends them all, the agents' too. What stays: the machines it approved, and what its turns did. After a leak, look for what the key did: the record names it on the turns it started and the keys it made, and the service log names it on every call it made. GET /api/v0/keys/{id}/made lists the turns that go on. With every key revoked, run agentbus open on the machine: its sign-in link needs no key. No body is read. " +
			"The caller's policy must allow revokeKey on the key, an action at permissions.",
		replies: []reply{{status: 204, doc: "Revoked.", empty: true}, fail(403, "The caller's policy refuses revokeKey: rule names the line."), fail(404, "No such key, or it is already revoked."),
			noKeys, storeFailed},
		serve: (*API).revokeKey},
}

// makeKey makes an API key, keeps its hash and records it. signIn marks the
// cockpit's. by is who made it, nil when the person did with no key (up, or
// agentbus open's socket).
// spec is its own lines (queue.CreateKeyBy). The value is returned once and
// never kept.
func (a *API) makeKey(name string, signIn bool, by *queue.By, spec policy.Spec) (MadeKey, error) {
	key, err := NewKey()
	if err != nil {
		return MadeKey{}, err
	}
	// The key or turn it is made by: checked with the insert, so a revoke
	// in flight wins (queue.ErrMakerRevoked).
	madeBy := ""
	switch {
	case by == nil:
	case by.Kind == event.ByPerson:
		madeBy = by.KeyID
	case by.Kind == event.ByAgent:
		madeBy = by.Turn
	}
	actor, _ := json.Marshal(jobs.EventBy(by))
	k, evicted, err := a.cfg.Keys.CreateKeyBy(queue.DefaultTeam, name, signIn, spec.Clone(), madeBy, HashOf(key), actor, a.cfg.Now())
	if err != nil {
		return MadeKey{}, err
	}
	// An agent that made it gets the value in a tool result: the record
	// hides it there (its prefix, and this process knows it).
	redact.Known.Pin(key)
	if evicted != nil {
		a.keyUse.forget(evicted.ID)
		a.logKey("key.revoked id=%s why=signin_limit", evicted.ID)
	}
	a.logKey("key.created id=%s", k.ID)
	// A key is made only with its record: when the record cannot be written
	// now, the new key is revoked again before anyone has its value (found in
	// review, 2026-12-09). Its making and its end are both due, so the record
	// gets both once it can be written.
	err = a.recordKeys()
	if err != nil {
		if _, rerr := a.cfg.Keys.RevokeKey(queue.DefaultTeam, k.ID, a.cfg.Now()); rerr != nil && a.cfg.Logf != nil {
			a.cfg.Logf("key.unrecorded id=%s revoke=failed", k.ID)
		}
		return MadeKey{}, err
	}
	v, err := a.keyView(k)
	if err != nil {
		return MadeKey{}, err
	}
	return MadeKey{KeyView: v, Key: key}, nil
}

// errKeyNotRecorded: a key change whose record could not be written.
var errKeyNotRecorded = errors.New("api: a key's record could not be written")

// recordKeys writes what the keys owe the record now, in the order it was done:
// a key change is never silent in the record. It says when it could not; what
// is left is still due, and control's tick writes it later.
func (a *API) recordKeys() error {
	if _, err := jobs.RecordDue(a.cfg.Keys, a.cfg.Store, a.cfg.Logf); err != nil {
		a.logKey("store.error what=%s", "key")
		return errKeyNotRecorded
	}
	return nil
}

func (a *API) logKey(format string, args ...any) {
	if a.cfg.Logf != nil {
		a.cfg.Logf(format, args...)
	}
}

func (a *API) createKey(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if a.cfg.Keys == nil {
		writeError(w, http.StatusServiceUnavailable, noKeysHere)
		return
	}
	data, err := io.ReadAll(r.Body)
	var body keyBody
	if err != nil || !decodeObjectBytes(data, &body) {
		writeError(w, http.StatusBadRequest, badKeyBody)
		return
	}
	if !queue.ValidKeyName(body.Name) {
		writeError(w, http.StatusBadRequest, "name needs 1 to 64 letters, digits, spaces, commas, dots, dashes or underscores")
		return
	}
	var spec policy.Spec // with none sent, it keeps every line of its maker
	if body.Policy != nil {
		var msg string
		if spec, msg = policyOf(body.Policy); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
	}
	// The door decided createKey on some key; here it is on this one's name.
	c, ask := callerOf(r), policy.Ask{Action: "createKey", On: policy.Named(policy.KeyType, body.Name)}
	if !c.decideAsk(a, w, ask) {
		return
	}
	made, err := a.makeKey(body.Name, false, c.actor(), spec)
	var gap *policy.Gap
	switch {
	case errors.As(err, &gap):
		a.refuse(w, c, ask, policy.Decision{Rule: gap.Error(), Key: ""})
		return
	case errors.Is(err, queue.ErrTooManyKeys):
		writeError(w, http.StatusConflict, "there are too many keys: revoke one first")
		return
	case a.writeKeyEnded(w, r, err):
		return
	case errors.Is(err, queue.ErrKeyNameReserved):
		writeError(w, http.StatusBadRequest, "names that start with cockpit are for the cockpit's sign-in keys: pick another")
		return
	case errors.Is(err, errKeyNotRecorded):
		writeError(w, http.StatusInternalServerError, keyNotMade)
		return
	case err != nil:
		a.internal(w)
		return
	}
	made.Warnings = spec.Warnings(a.existsFor(c))
	writeJSON(w, http.StatusCreated, made)
}

// policyOf reads raw, a request's policy, as a tree (policy.SpecOf), so an
// empty on or a null allow is refused rather than read as absent. msg says
// why it is refused, or "".
func policyOf(raw json.RawMessage) (spec policy.Spec, msg string) {
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil || tree == nil {
		return spec, "policy: must be an object with allow and forbid"
	}
	spec, r := policy.SpecOf(tree)
	if r != nil {
		return policy.Spec{}, "policy." + r.Error()
	}
	return spec, ""
}

// existsFor says whether an object a line names exists, for its warnings
// (policy.Exists), and only of what c may read: no warning, for the rest,
// tells it nothing.
func (a *API) existsFor(c *caller) policy.Exists {
	reads := func(action string, ask policy.Ask) bool {
		ask.Action = action
		return c.Decide(ask).Allow
	}
	return func(typ, name string) (exists, sure bool) {
		ask := policy.Ask{On: policy.Named(typ, name)}
		switch typ {
		case policy.Agent:
			if a.cfg.Agents == nil || !reads("getAgent", ask) {
				return false, false
			}
			_, bare := harness.Get(name) // a turn may name a harness by itself
			return bare || slices.ContainsFunc(a.cfg.Agents.List(), func(ag agents.Agent) bool { return ag.Name == name }), true
		case policy.Session:
			if !reads("getSession", ask) {
				return false, false
			}
			_, found, err := a.workspaceOf(name)
			return found, err == nil
		case policy.Integration:
			if a.cfg.Integrations == nil || !reads("getIntegration", policy.Ask{}) {
				return false, false
			}
			_, kept := a.cfg.Integrations.Get(name)
			return kept, true
		case policy.KeyType:
			if a.cfg.Keys == nil || !reads("getKey", ask) {
				return false, false
			}
			ks, err := a.cfg.Keys.Keys(queue.DefaultTeam)
			return slices.ContainsFunc(ks, func(k queue.Key) bool { return k.ID == name || k.Name == name }), err == nil
		}
		return false, false
	}
}

// readsKey says c's policy lets it read key k, for a list.
func (c *caller) readsKey(k queue.Key) bool {
	return c.Decide(policy.Ask{Action: "getKey", On: policy.Named(policy.KeyType, k.ID), Also: policy.Named(policy.KeyType, k.Name)}).Allow
}

// keyViews are ks as the API answers them, each with the keys above it.
func (a *API) keyViews(ks []queue.Key) ([]KeyView, error) {
	all, err := a.cfg.Keys.Keys(queue.DefaultTeam)
	if err != nil {
		return nil, err
	}
	above := make(map[string]string, len(all))
	for _, k := range all {
		above[k.ID] = k.MadeBy
	}
	out := make([]KeyView, 0, len(ks))
	for _, k := range ks {
		v := KeyView{Key: k, Inherits: []string{}}
		for up := k.MadeBy; up != "" && !slices.Contains(v.Inherits, up); up = above[up] {
			v.Inherits = append(v.Inherits, up)
		}
		out = append(out, v)
	}
	return out, nil
}

func (a *API) keyView(k queue.Key) (KeyView, error) {
	vs, err := a.keyViews([]queue.Key{k})
	if err != nil {
		return KeyView{}, err
	}
	return vs[0], nil
}

func (a *API) listKeys(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Keys == nil {
		writeError(w, http.StatusServiceUnavailable, noKeysHere)
		return
	}
	ks, err := a.cfg.Keys.Keys(queue.DefaultTeam)
	if err != nil {
		a.internal(w)
		return
	}
	// One the caller's policy may not read is left out.
	c := callerOf(r)
	out, err := a.keyViews(slices.DeleteFunc(ks, func(k queue.Key) bool { return !c.readsKey(k) }))
	if err != nil {
		a.internal(w)
		return
	}
	writeJSON(w, http.StatusOK, KeyList{Keys: out})
}

// answerKey writes key id, or 404.
func (a *API) answerKey(w http.ResponseWriter, id string) {
	if a.cfg.Keys == nil {
		writeError(w, http.StatusServiceUnavailable, noKeysHere)
		return
	}
	k, err := a.cfg.Keys.Key(queue.DefaultTeam, id)
	if errors.Is(err, queue.ErrNotFound) {
		writeError(w, http.StatusNotFound, noKey)
		return
	}
	var v KeyView
	if err == nil {
		v, err = a.keyView(k)
	}
	if err != nil {
		a.internal(w)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (a *API) getKey(w http.ResponseWriter, r *http.Request, id string) { a.answerKey(w, id) }

// getOwnKey answers the key the request came with, or the key a turn acts
// with: the last key of its chain, before what its mode takes away.
func (a *API) getOwnKey(w http.ResponseWriter, r *http.Request) {
	c := callerOf(r)
	id := c.KeyID
	for i := len(c.Chain) - 1; i >= 0 && id == ""; i-- {
		if k := c.Chain[i].Key; strings.HasPrefix(k, "key_") {
			id = k
		}
	}
	a.answerKey(w, id)
}

func (a *API) getKeyMade(w http.ResponseWriter, r *http.Request, id string) {
	if a.cfg.Keys == nil {
		writeError(w, http.StatusServiceUnavailable, noKeysHere)
		return
	}
	turns, turnOns, found, err := a.cfg.Keys.OpenWork(queue.DefaultTeam, id)
	if err != nil {
		a.internal(w)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "no such key")
		return
	}
	ks, ons, err := a.cfg.Keys.MadeBelow(queue.DefaultTeam, id)
	if err != nil {
		a.internal(w)
		return
	}
	c := callerOf(r)
	views := func(ons []queue.On) []OnView {
		out := []OnView{}
		for _, on := range ons {
			if c.keepsIn("listOns", on.Session) && (on.Filter.Session == "" || c.keepsIn("listOns", on.Filter.Session)) {
				out = append(out, onView(on))
			}
		}
		return out
	}
	// An on is in one group: what a revoke ends does not go on.
	turnOns = slices.DeleteFunc(turnOns, func(on queue.On) bool {
		return slices.ContainsFunc(ons, func(o queue.On) bool { return o.ID == on.ID })
	})
	var below []queue.Key
	agentsBelow := []KeyAgent{}
	named := map[ids.AgentID]string{}
	if a.cfg.Agents != nil {
		for _, ag := range a.cfg.Agents.List() {
			named[ag.ID] = ag.Name
		}
	}
	for _, k := range ks {
		switch name := named[k.Agent]; {
		case k.Agent == "":
			if k.ID != id && c.readsKey(k) {
				below = append(below, k)
			}
		default:
			if name == "" {
				name = string(k.Agent)
			}
			if c.Decide(policy.Ask{Action: "getAgent", On: policy.Named(policy.Agent, name)}).Allow {
				agentsBelow = append(agentsBelow, KeyAgent{ID: k.Agent, Name: name, KeyID: k.ID})
			}
		}
	}
	out := KeyMade{Ends: KeyEnds{Agents: agentsBelow, Ons: views(ons)}, GoesOn: KeyGoesOn{Turns: []OpenTurn{}, Ons: views(turnOns)}}
	if out.Ends.Keys, err = a.keyViews(below); err != nil {
		a.internal(w)
		return
	}
	refs := make([]store.TurnRef, 0, len(turns))
	for _, j := range turns {
		refs = append(refs, store.TurnRef{Session: turnSession(j), Turn: j.Turn})
	}
	held, err := a.cfg.Store.HeldTurns(refs)
	if err != nil {
		a.internal(w)
		return
	}
	for _, j := range turns {
		if c.keepsIn("listTurns", turnSession(j)) {
			out.GoesOn.Turns = append(out.GoesOn.Turns, OpenTurn{ID: j.Turn, Session: turnSession(j), Agent: j.Spec.AgentID, State: jobState(j, held), Asked: j.Created})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) updateKey(w http.ResponseWriter, r *http.Request, id string) {
	if a.cfg.Keys == nil {
		writeError(w, http.StatusServiceUnavailable, noKeysHere)
		return
	}
	data, err := io.ReadAll(r.Body)
	var body keyPatchBody
	if err != nil || !decodeObjectBytes(data, &body) || body.Version == nil || body.Policy == nil {
		writeError(w, http.StatusBadRequest, badKeyPatch)
		return
	}
	spec, msg := policyOf(body.Policy)
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	c := callerOf(r)
	actor, _ := json.Marshal(jobs.EventBy(c.actor()))
	k, err := a.cfg.Keys.UpdateKey(queue.DefaultTeam, id, callerRef(r), *body.Version, spec, actor, a.cfg.Now())
	refused := func(why string) {
		a.refuse(w, c, policy.Ask{Action: "updateKey", On: policy.Named(policy.KeyType, id)}, policy.Decision{Rule: why})
	}
	var stale *queue.KeyVersionError
	var widens *queue.KeyWidens
	var signIn *queue.SignInKeyPolicy
	var gap *policy.Gap
	switch {
	case a.writeKeyEnded(w, r, err):
		return
	case errors.Is(err, queue.ErrNotFound):
		writeError(w, http.StatusNotFound, noKey)
		return
	case errors.As(err, &stale):
		writeJSON(w, http.StatusConflict, KeyStale{Error: "the key's policy changed since that version: read it again", Version: stale.Version})
		return
	case errors.As(err, &widens):
		refused("a key only narrows itself: " + widens.Why)
		return
	case errors.As(err, &gap):
		refused(gap.Error())
		return
	case errors.As(err, &signIn):
		writeError(w, http.StatusBadRequest, "this key is a cockpit sign-in: it holds no policy of its own and acts as the key "+signIn.Holds+", so nothing was changed; change that key's policy (PATCH /api/v0/keys/"+signIn.Holds+"), or revoke this one to end the sign-in")
		return
	case errors.Is(err, queue.ErrNotAbove):
		refused("only the key itself, or a key above it, changes its policy")
		return
	case errors.Is(err, queue.ErrRootKey):
		refused("only the root key changes its own policy")
		return
	case err != nil:
		a.internal(w)
		return
	}
	a.logKey("key.updated id=%s version=%d", k.ID, k.Version)
	if a.recordKeys() != nil {
		writeError(w, http.StatusInternalServerError, keyChangedNotRecorded)
		return
	}
	v, err := a.keyView(k)
	if err != nil {
		a.internal(w)
		return
	}
	v.Warnings = spec.Warnings(a.existsFor(c))
	writeJSON(w, http.StatusOK, v)
}

func (a *API) revokeKey(w http.ResponseWriter, r *http.Request, id string) {
	if a.cfg.Keys == nil {
		writeError(w, http.StatusServiceUnavailable, noKeysHere)
		return
	}
	actor, _ := json.Marshal(jobs.EventBy(callerOf(r).actor()))
	k, err := a.cfg.Keys.RevokeKeyBy(queue.DefaultTeam, id, callerRef(r), actor, a.cfg.Now())
	switch {
	case writeRevoked(w, err):
		return
	case errors.Is(err, queue.ErrNotFound):
		writeError(w, http.StatusNotFound, "no such key, or it is already revoked")
		return
	case err != nil:
		a.internal(w)
		return
	}
	a.keyUse.forget(k.ID)
	a.logKey("key.revoked id=%s why=asked", k.ID)
	if a.recordKeys() != nil {
		writeError(w, http.StatusInternalServerError, keyRevokedNotRecorded)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// callerRef is r's caller as the queue names it: the turn id for a turn
// token, else the API key id, else "" when no key or turn sent the request. A
// turn's own calls work until it ends, so the queue checks no key for one
// (queue/live.go).
func callerRef(r *http.Request) string {
	c := callerOf(r)
	if c.Turn != "" {
		return c.Turn
	}
	return c.KeyID
}

// withLive runs write while holding the key store's write transaction, only if
// r's key is live (queue.WithLive). Control wires Config.Keys and
// Config.Queue to the same queue so this check and the queue's own live(tx)
// checks read one table under one lock. When the service has no key store or
// the request used no key or turn token, write runs directly. write must not
// call back into the queue or key store.
func (a *API) withLive(r *http.Request, write func() error) error {
	ref := callerRef(r)
	if a.cfg.Keys == nil || ref == "" {
		return write()
	}
	return a.cfg.Keys.WithLive(queue.DefaultTeam, ref, write)
}

// writeRevoked writes 401 when err is queue.ErrTreeRevoked and reports whether
// it did.
func writeRevoked(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, queue.ErrTreeRevoked) {
		return false
	}
	writeError(w, http.StatusUnauthorized, "a valid bearer token is required")
	return true
}

// writeKeyEnded answers work that was refused because a key it needs has ended,
// and reports whether err was that. It is the one place that says so, for a
// turn, a key and an agent alike: 401 when it is the caller's own API key,
// revoked while the request was in flight, else 403 naming the key. That is the
// key of the agent asked for, or of the agent whose turn asks: such a turn
// finishes, and makes nothing that outlives it.
func (a *API) writeKeyEnded(w http.ResponseWriter, r *http.Request, err error) bool {
	if !errors.Is(err, queue.ErrTreeRevoked) && !errors.Is(err, queue.ErrMakerRevoked) {
		return false
	}
	if id := callerOf(r).KeyID; id != "" && a.cfg.Keys != nil && errors.Is(a.cfg.Keys.Live(queue.DefaultTeam, id), queue.ErrTreeRevoked) {
		return writeRevoked(w, queue.ErrTreeRevoked)
	}
	why := "a key this needs has ended"
	var ended *queue.KeyEnded
	if errors.As(err, &ended) {
		why = ended.Why()
	}
	writeError(w, http.StatusForbidden, why+", so nothing new is started or made with it or below it")
	return true
}

// keyOf is the key not revoked whose SHA-256 is sum.
func (a *API) keyOf(sum [32]byte) (queue.Key, bool) {
	if a.cfg.Keys == nil {
		return queue.Key{}, false
	}
	k, err := a.cfg.Keys.KeyByHash(hex.EncodeToString(sum[:]))
	if err != nil {
		return queue.Key{}, false
	}
	return k, true
}

// noteKeyUse notes a use of key id at most once a minute (its last_used),
// once the request has been admitted.
func (a *API) noteKeyUse(id string) {
	if a.cfg.Keys == nil {
		return
	}
	if now := a.cfg.Now(); a.keyUse.due(id, now) {
		_ = a.cfg.Keys.KeyUsed(id, now)
	}
}

// keyUses is when each key's use was last written, so a key in steady use
// writes its last_used once a minute, not on every call.
type keyUses struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func (u *keyUses) due(id string, now time.Time) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.last == nil {
		u.last = map[string]time.Time{}
	}
	minute := now.Truncate(time.Minute)
	if u.last[id].Equal(minute) {
		return false
	}
	u.last[id] = minute
	return true
}

func (u *keyUses) forget(id string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.last, id)
}

// CallerNote is who a request came from, as the door resolved it, for the
// service log's line of the request: never a key's value, only its name,
// which control keeps.
type CallerNote struct {
	// Kind is person (an API key), agent (a turn's token), or "" when no
	// token was taken.
	Kind string
	// KeyName is the API key's name, for person.
	KeyName string
}

type noteKey struct{}

// NoteCaller gives r a note the door fills in once it resolves r's token.
func NoteCaller(r *http.Request) (*http.Request, *CallerNote) {
	n := &CallerNote{}
	return r.WithContext(context.WithValue(r.Context(), noteKey{}, n)), n
}

// noteCaller fills r's note, if it has one, with g's caller.
func noteCaller(r *http.Request, g run.Grant) {
	n, ok := r.Context().Value(noteKey{}).(*CallerNote)
	if !ok {
		return
	}
	if g.Turn != "" {
		n.Kind = event.ByAgent
		return
	}
	n.Kind, n.KeyName = event.ByPerson, g.KeyName
}
