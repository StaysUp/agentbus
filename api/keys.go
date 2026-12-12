package api

// API keys (0.6.15, his call 2026-12-09). Every key is the same kind: a name
// and the person's authority, no scopes. Its value is shown once, in the
// reply that makes it; control keeps only its SHA-256 (queue/keys.go). It
// works until revoked. Any key may be revoked, the first and the last
// included, so a leaked key can always be shut off: agentbus open on the
// machine is the way back in (signin.go, fromMachine), and no key is needed
// for it. The person's first key is made at setup, or on an upgrade is the
// token the data folder kept before (cmd/agentbus, firstKey); it is only
// the first. Where a person keeps a key is theirs; AgentBus never asks.
//
// Any key may make, list and revoke keys (run.ActKeys), as may a Direct
// agent's turn, which acts for the person; a Copy or Sandbox turn may not.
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
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/redact"
	"github.com/staysup/agentbus/run"
)

// KeyStore keeps the person's API keys by hash. Control's is its queue
// (queue/keys.go).
type KeyStore interface {
	CreateKey(team, name string, signIn bool, maker, keyHash string, now time.Time) (queue.Key, *queue.Key, error)
	KeyByHash(keyHash string) (queue.Key, error)
	Keys(team string) ([]queue.Key, error)
	RevokeKey(team, id string, now time.Time) (queue.Key, error)
	KeyUsed(id string, now time.Time) error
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
	return gateway.PersonTokenPrefix + hex.EncodeToString(b), nil
}

// Fixed wording.
const (
	noKeysHere = "this service keeps no keys: it is not control"
	// keyNotMade: the record could not be written, so the key was not made.
	keyNotMade = "the key was not made: the record could not be written"
	// keyRevokedNotRecorded: the key is revoked, its record is missing.
	keyRevokedNotRecorded = "the key is revoked, but the record could not be written"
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
	Keys []queue.Key `json:"keys" doc:"The keys not revoked, oldest first: id, name, when made and when last used. Never a value or a hash."`
}

var noKeys = fail(http.StatusServiceUnavailable, "This service keeps no keys: it is not control.")

var apiKeyRoutes = []route{
	{method: "POST", path: "/api/v0/keys", op: "createKey", action: run.ActKeys,
		at:      atNothing,
		tag:     "API keys",
		summary: "Create an API key",
		doc: "Make an API key, with a name. Every key is the same kind: the person's authority, no scopes. " +
			"The reply holds its value this once; control keeps only its hash. Every call made with it is recorded under its name: by on what it applies, discards, updates or closes, key_name in from on the turns it starts, a key.created event, and a line in the service log. Its value never is. " +
			"Any key may call this, and a Direct agent's turn, which acts for the person; a Copy or Sandbox turn gets 403. If the record cannot be written the key is not made: 500.",
		body: KeyRequest{},
		replies: []reply{ok(201, MadeKey{}, "Made. key is its value, this once."), badRequest,
			fail(409, "There are too many keys: revoke one first."), noKeys, storeFailed},
		serve: plain((*API).createKey)},
	{method: "GET", path: "/api/v0/keys", op: "listKeys", action: run.ActKeys,
		at:      atNothing,
		tag:     "API keys",
		summary: "List API keys",
		doc: "The keys not revoked: id, name, when made and when last used (to the minute). Never a value or a hash. " +
			"The cockpit's sign-ins are here too, named after the browser and the day (cockpit, Chrome, Dec 9): each one-time sign-in link makes one, and past 10 of them the one used longest ago is revoked. " +
			"Any key may call this, and a Direct agent's turn.",
		replies: []reply{ok(200, KeyList{}, "The keys."), noKeys, storeFailed},
		serve:   plain((*API).listKeys)},
	{method: "DELETE", path: "/api/v0/keys/{id}", op: "revokeKey", action: run.ActKeys,
		at:      atNothing,
		idDoc:   "An API key's id (key_ and 16 hex digits), from GET /api/v0/keys.",
		tag:     "API keys",
		summary: "Revoke an API key",
		doc: "Revoke an API key: from now it gets 401, its requests in flight (an event stream it opened) end, and sign-in codes it made trade for nothing. A key may revoke itself. What was done with it stays in the record under its name, and a key.revoked event says who revoked it. " +
			"Any key may be revoked, the one sending this and the last one included, so a leaked key can always be shut off. A revoke shuts off the key itself, not what was done with it. Among what stays: the turns it started keep running, and a Direct one can still make keys (stop them with POST /api/v0/turns/{id}/stop); the keys it made keep working, through this route or a sign-in code it made (revoke them too); and so do the machines it approved and the triggers it registered. After a leak, look for what the key did: the record names it on the turns it started and the keys it made, and the service log names it on every call it made. With every key revoked, run agentbus open on the machine: its sign-in link needs no key. No body is read. " +
			"Any key may call this, and a Direct agent's turn.",
		replies: []reply{{status: 204, doc: "Revoked.", empty: true}, fail(404, "No such key, or it is already revoked."),
			noKeys, storeFailed},
		serve: (*API).revokeKey},
}

// makeKey makes an API key, keeps its hash and records it. signIn marks the
// cockpit's. by is who made it, nil when AgentBus did. The value is returned
// once and never kept.
func (a *API) makeKey(name string, signIn bool, by *queue.By) (MadeKey, error) {
	key, err := NewKey()
	if err != nil {
		return MadeKey{}, err
	}
	// The key it is made through, when a key is: checked with the insert,
	// so a revoke in flight wins (queue.ErrMakerRevoked).
	maker := ""
	if by != nil && by.Kind == event.ByPerson {
		maker = by.KeyID
	}
	k, revoked, err := a.cfg.Keys.CreateKey(queue.DefaultTeam, name, signIn, maker, HashOf(key), a.cfg.Now())
	if err != nil {
		return MadeKey{}, err
	}
	// A Direct agent that made it gets the value in a tool result: the record
	// hides it there (its prefix, and this process knows it).
	redact.Known.Pin(key)
	if revoked != nil {
		a.keyUse.forget(revoked.ID)
		a.forgetCodesOf(revoked.ID)
		a.keyReqs.end(revoked.ID)
	}
	// A key is made only with its record: when the record cannot be
	// written, the new key is revoked again before anyone has its value
	// (found in review, 2026-12-09).
	err = nil
	if revoked != nil {
		err = a.recordKey(event.Event{Kind: event.KeyRevoked, KeyID: revoked.ID, KeyName: revoked.Name},
			"key.revoked id=%s why=signin_limit", revoked.ID)
	}
	if err == nil {
		err = a.recordKey(event.Event{Kind: event.KeyCreated, KeyID: k.ID, KeyName: k.Name, By: jobs.EventBy(by)},
			"key.created id=%s", k.ID)
	}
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

// errKeyNotRecorded: a key change whose record could not be written.
var errKeyNotRecorded = errors.New("api: a key's record could not be written")

// recordKey writes e, a key's creation or revocation, to the record, and
// says when it could not: a key change is never silent in the record.
func (a *API) recordKey(e event.Event, format string, args ...any) error {
	if a.cfg.Logf != nil {
		a.cfg.Logf(format, args...)
	}
	e.ID, e.Time = newEventID(), a.cfg.Now().UTC()
	if _, _, err := a.cfg.Store.Append(e); err != nil {
		if a.cfg.Logf != nil {
			a.cfg.Logf("store.error what=%s", e.Kind)
		}
		return errKeyNotRecorded
	}
	return nil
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
	made, err := a.makeKey(body.Name, false, callerOf(r).actor())
	switch {
	case errors.Is(err, queue.ErrTooManyKeys):
		writeError(w, http.StatusConflict, "there are too many keys: revoke one first")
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
	k, err := a.cfg.Keys.RevokeKey(queue.DefaultTeam, id, a.cfg.Now())
	switch {
	case errors.Is(err, queue.ErrNotFound):
		writeError(w, http.StatusNotFound, "no such key, or it is already revoked")
		return

	case err != nil:
		a.internal(w)
		return
	}
	a.keyUse.forget(k.ID)
	// Shut off now, not later: its codes and its requests in flight end
	// with it (found in review, 2026-12-09).
	a.forgetCodesOf(k.ID)
	defer a.keyReqs.end(k.ID) // after the answer, when this request is its own
	// The key stays revoked either way: shutting a key off comes first.
	if a.recordKey(event.Event{Kind: event.KeyRevoked, KeyID: k.ID, KeyName: k.Name, By: jobs.EventBy(callerOf(r).actor())},
		"key.revoked id=%s", k.ID) != nil {
		writeError(w, http.StatusInternalServerError, keyRevokedNotRecorded)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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

// keyActive reports whether r's bearer token still names unrevoked key id,
// without noting a second use or falling through to runner tokens.
func (a *API) keyActive(r *http.Request, id string) bool {
	if a.cfg.Keys == nil {
		return false
	}
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return false
	}
	k, err := a.cfg.Keys.KeyByHash(HashOf(got))
	return err == nil && k.ID == id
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

// keyRequests are the requests in flight of each key, so a revoke ends them:
// a stream (GET /api/v0/events) the key opened stops at once, not when its
// connection drops (found in review, 2026-12-09).
type keyRequests struct {
	mu   sync.Mutex
	next int
	open map[string]map[int]context.CancelFunc
}

// add enters a request of key id, ended by cancel; done takes it out.
func (k *keyRequests) add(id string, cancel context.CancelFunc) (done func()) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.open == nil {
		k.open = map[string]map[int]context.CancelFunc{}
	}
	if k.open[id] == nil {
		k.open[id] = map[int]context.CancelFunc{}
	}
	n := k.next
	k.next++
	k.open[id][n] = cancel
	return func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		delete(k.open[id], n)
		if len(k.open[id]) == 0 {
			delete(k.open, id)
		}
	}
}

// end ends every request in flight of key id.
func (k *keyRequests) end(id string) {
	k.mu.Lock()
	cancels := k.open[id]
	delete(k.open, id)
	k.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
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
