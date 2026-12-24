package api

// API keys (0.6.15, his call 2026-12-09). Every key has a name and a policy
// (0.6.16: Direct, the person's, for every key). Its value is shown once, in the
// reply that makes it; control keeps only its SHA-256 (queue/keys.go). It
// works until revoked. Any key may be revoked, the first and the last
// included, so a leaked key can always be shut off: agentbus open on the
// machine is the way back in (signin.go, fromMachine), and no key is needed
// for it. The person's first key is made at setup, or on an upgrade is the
// token the data folder kept before (cmd/agentbus, firstKey); it is only
// the first. Where a person keeps a key is theirs; AgentBus never asks.
//
// Every actor has a key, and every key has a policy (package policy, his
// call 2026-12-10). A key is made with a policy within its maker's
// (policy.Policy.Within), and made_by names the key that made it. A Direct
// agent's turn makes keys with its agent's key, and a cockpit sign-in with the
// key that made the sign-in (queue/agents.go, actingKey). An agent's own key is
// made with the agent (POST /api/v0/agents) and never here. In this release every key is Direct, the
// person's: only a Direct maker (any key of the person's, or a Direct
// agent's turn) holds run.ActKeys, and a Copy or Sandbox turn makes no key,
// since a key is tied to no copy.
//
// Revoking a key only marks it. It and every key made below it are refused
// from their next use (queue/live.go). Turns that run finish, and requests in
// flight end by themselves.
//
// The record names the person through the key on what it does, from
// control's table and never from the request: by on an apply, a discard, an
// update or a close; from on the turns it starts (control binds the key to
// the turn's events, jobs/record.go); key.created and key.revoked; and one
// service.log line per call (NoteCaller). A key's value and every header
// stay out of all of them.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/staysup/agentbus/tokenshape"
	"net/http"
	"sync"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/redact"
	"github.com/staysup/agentbus/run"
)

// KeyStore keeps the person's API keys by hash. Control's is its queue
// (queue/keys.go).
type KeyStore interface {
	CreateKeyBy(team, name string, signIn bool, mode, madeBy, keyHash string, actor json.RawMessage, now time.Time) (queue.Key, *queue.Key, error)
	// SettleDue gives what the store owes the record: each key's making and
	// end, marked in the write that did it (jobs.RecordDue).
	SettleDue(page int, write func(queue.Due) error, aside func(queue.Due)) (int, error)
	KeyByHash(keyHash string) (queue.Key, error)
	Keys(team string) ([]queue.Key, error)
	RevokeKey(team, id string, now time.Time) (queue.Key, error)
	RevokeKeyBy(team, id, by string, actor json.RawMessage, now time.Time) (queue.Key, error)
	KeyUsed(id string, now time.Time) error
	// Live is the one answer to whether a key is live: every key above it is
	// (queue.Live). KeyByHash and CreateKey ask it inside.
	Live(team, ref string) error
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
	// keyWiderThanMaker: a key whose policy is not within its maker's.
	keyWiderThanMaker = "a key is made with a policy within its maker's, and every key is Direct: only the person's keys and a Direct agent's turn make keys"
)

// KeyRequest is POST /api/v0/keys's body.
type KeyRequest struct {
	Name string `json:"name" doc:"What the key is for, such as deploy script: 1 to 64 letters, digits, spaces, commas, dots, dashes or underscores, not starting with the word cockpit, which the cockpit's sign-in keys use. The record and the service log name it on everything done with it."`
}

// MadeKey is POST /api/v0/keys's reply: the key, this once.
type MadeKey struct {
	ID      string    `json:"id" doc:"The key's id (key_ and 16 hex digits). DELETE /api/v0/keys/{id} revokes it."`
	Name    string    `json:"name" doc:"The name it was made with."`
	Created time.Time `json:"created" doc:"When it was made."`
	Key     string    `json:"key" doc:"The key, shown this once: send it as the bearer token. Control keeps only its hash, so it cannot be shown again. Keep it where you keep secrets: a password manager, the Keychain, an environment variable or a 0600 file."`
}

// KeyList is GET /api/v0/keys's reply.
type KeyList struct {
	Keys []queue.Key `json:"keys" doc:"The keys not revoked, oldest first: id, name, policy, who made it, when made and when last used. Never a value or a hash."`
}

var noKeys = fail(http.StatusServiceUnavailable, "This service keeps no keys: it is not control.")

var apiKeyRoutes = []route{
	{method: "POST", path: "/api/v0/keys", op: "createKey", level: policy.Permissions, action: run.ActKeys,
		at:      atNothing,
		tag:     "API keys",
		summary: "Create an API key",
		doc: "Make an API key, with a name. Every key has a policy, the same as its maker's or narrower, and in this release every key is direct: the person's authority. made_by names the key that made it: for a key a Direct agent's turn makes, that agent's key, and for one a cockpit sign-in makes, the key that made the sign-in. Revoking the maker, or any key above it, ends this key too; so does removing the agent whose key made it. A key made by a turn keeps working after that turn ends. An agent's own key is made with the agent (POST /api/v0/agents), never here. " +
			"The reply holds its value this once; control keeps only its hash. Every call made with it is recorded under its name: by on what it applies, discards, updates or closes, key_name in from on the turns it starts, a key.created event, and a line in the service log. Its value never is. " +
			"Any key may call this, and a Direct agent's turn, which acts for the person; a Copy or Sandbox turn gets 403, since a key is tied to no copy. If the record cannot be written the key is not made: 500.",
		body: KeyRequest{},
		replies: []reply{ok(201, MadeKey{}, "Made. key is its value, this once."), badRequest,
			fail(403, "The caller's policy does not hold the key's: a Copy or Sandbox turn makes no key. Or the caller is a turn whose agent's key has ended; error names the key."),
			fail(409, "There are too many keys: 200 keys work. Revoke one first; a key below a revoked key counts for nothing."), noKeys, storeFailed},
		serve: plain((*API).createKey)},
	{method: "GET", path: "/api/v0/keys", op: "listKeys", level: policy.Permissions, action: run.ActKeys,
		at:      atNothing,
		tag:     "API keys",
		summary: "List API keys",
		doc: "The keys not revoked: id, name, policy, who made it (made_by), when made and when last used (to the minute). Never a value or a hash. " +
			"The cockpit's sign-ins are here too, named after the browser and the day (cockpit, Chrome, Dec 9): each one-time sign-in link makes one, and past 10 of them the one used longest ago is revoked. " +
			"So is each agent's own key: agent names the agent. It has no value, so nothing can be sent with it; the agent's turns act with it. " +
			"Any key may call this, and a Direct agent's turn.",
		replies: []reply{ok(200, KeyList{}, "The keys."), noKeys, storeFailed},
		serve:   plain((*API).listKeys)},
	{method: "DELETE", path: "/api/v0/keys/{id}", op: "revokeKey", level: policy.Permissions, action: run.ActKeys,
		at:      atNothing,
		idDoc:   "An API key's id (key_ and 16 hex digits), from GET /api/v0/keys.",
		tag:     "API keys",
		summary: "Revoke an API key",
		doc: "Revoke a key: it is refused from its next use, with 401, and so is every key made below it, at any depth (made_by). A sign-in code it made trades for nothing. Revoking an agent's own key ends the agent: it takes no new turn, and its homes are removed from its machines once no turn of it is left. " +
			"A built-in agent's key, one whose agent is a harness's name such as claude, can be revoked too: then no turn names that harness by itself. Only a new root key brings it back, which agentbus open makes once the root key was revoked; or save an agent on that harness and name it. " +
			"Turns that run finish, and their own calls keep working until they end; stop one with POST /api/v0/turns/{id}/stop. A request already open, such as an event stream, stays open until it closes. " +
			"A turn acts with its agent's key alone. The key that asked for it was checked when it asked, so revoking that one stops no turn: those it asked for run, and those that wait start. " +
			"A new turn is refused with 403, which names the ended key, when its agent's key has ended, or the key of the agent whose turn asks. So is a folder job that turn asks for, such as an apply, a discard or a preview. A turn that still waits when its agent's key ends is cancelled, with reason revoked, when a runner would take it. " +
			"A key may revoke itself. What was done stays in the record under each key's name, and one key.revoked event says who revoked this key. " +
			"Any key may be revoked, the one sending this, the last one and the root key included, so a leaked key can always be shut off. The root key is the first one, and made_by leads every other key to it: revoking it ends them all, the agents' too. What stays: the machines it approved, and what its turns did. After a leak, look for what the key did: the record names it on the turns it started and the keys it made, and the service log names it on every call it made. With every key revoked, run agentbus open on the machine: its sign-in link needs no key. No body is read. " +
			"Any key may call this, and a Direct agent's turn.",
		replies: []reply{{status: 204, doc: "Revoked.", empty: true}, fail(404, "No such key, or it is already revoked."),
			noKeys, storeFailed},
		serve: (*API).revokeKey},
}

// keyPolicy is the policy every key is made with in this release: Direct,
// the person's.
var keyPolicy = policy.Of(policy.Direct)

// errKeyWider: a key's maker's policy does not hold the key's.
var errKeyWider = errors.New("api: a key's policy is wider than its maker's")

// makeKey makes an API key, keeps its hash and records it. signIn marks the
// cockpit's. by is who made it, nil when the person did with no key (up, or
// agentbus open's socket); maker is its policy, the person's when by is nil.
// The key's policy (keyPolicy) must be within maker (errKeyWider). The value
// is returned once and never kept.
func (a *API) makeKey(name string, signIn bool, by *queue.By, maker policy.Policy) (MadeKey, error) {
	if !keyPolicy.Within(maker) {
		return MadeKey{}, errKeyWider
	}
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
	k, evicted, err := a.cfg.Keys.CreateKeyBy(queue.DefaultTeam, name, signIn, keyPolicy.Mode, madeBy, HashOf(key), actor, a.cfg.Now())
	if err != nil {
		return MadeKey{}, err
	}
	// A Direct agent that made it gets the value in a tool result: the record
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
	return MadeKey{ID: k.ID, Name: k.Name, Created: k.Created, Key: key}, nil
}

// makerRevoked is the 401 for a key asked for through a key revoked while
// the request was in flight.
const makerRevoked = "the key this was sent with was revoked; no key was made"

// turnMakerEnded is the 403 for a key a running turn asks for once its agent's
// key has ended: the turn finishes, and makes nothing that outlives it.
const turnMakerEnded = "your agent's key has ended, so your turn makes no key; no key was made"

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
	var body KeyRequest
	if !decodeObject(r, &body) {
		writeError(w, http.StatusBadRequest, "the body must be {\"name\": \"...\"}")
		return
	}
	if !queue.ValidKeyName(body.Name) {
		writeError(w, http.StatusBadRequest, "name needs 1 to 64 letters, digits, spaces, commas, dots, dashes or underscores")
		return
	}
	c := callerOf(r)
	made, err := a.makeKey(body.Name, false, c.actor(), c.Policy)
	switch {
	case errors.Is(err, errKeyWider):
		writeError(w, http.StatusForbidden, keyWiderThanMaker)
		return
	case errors.Is(err, queue.ErrTooManyKeys):
		writeError(w, http.StatusConflict, "there are too many keys: revoke one first")
		return
	case errors.Is(err, queue.ErrMakerRevoked) && c.Turn != "":
		writeError(w, http.StatusForbidden, turnMakerEnded)
		return
	case errors.Is(err, queue.ErrMakerRevoked):
		writeError(w, http.StatusUnauthorized, makerRevoked)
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
	writeJSON(w, http.StatusCreated, made)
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
	writeJSON(w, http.StatusOK, KeyList{Keys: ks})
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

// writeKeyEnded answers a turn that was not made because a key it needs has
// ended, and reports whether err was that: 401 when it is the caller's own API
// key, revoked while the request was in flight, else 403 naming the key. That
// is the key of the agent asked for, or of the agent whose turn asks.
func (a *API) writeKeyEnded(w http.ResponseWriter, r *http.Request, err error) bool {
	if !errors.Is(err, queue.ErrTreeRevoked) {
		return false
	}
	if id := callerOf(r).KeyID; id != "" && a.cfg.Keys != nil && errors.Is(a.cfg.Keys.Live(queue.DefaultTeam, id), queue.ErrTreeRevoked) {
		return writeRevoked(w, err)
	}
	why := "a key it needs has ended"
	var ended *queue.KeyEnded
	if errors.As(err, &ended) {
		why = ended.Why()
	}
	writeError(w, http.StatusForbidden, "the turn was not started: "+why+", so no new turn acts with it or below it")
	return true
}

// writeJobKeyEnded answers a folder job, such as an apply, that was not made
// because a key it needs has ended, and reports whether err was that: 401 for an
// API key, as writeRevoked does; 403 naming the key for a turn, whose own token
// works still but whose agent's key has ended.
func writeJobKeyEnded(w http.ResponseWriter, r *http.Request, err error) bool {
	var ended *queue.KeyEnded
	if callerOf(r).Turn == "" || !errors.As(err, &ended) {
		return writeRevoked(w, err)
	}
	writeError(w, http.StatusForbidden, "nothing was done: "+ended.Why()+", so your turn asks for no more work")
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
