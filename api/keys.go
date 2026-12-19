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
// (policy.Policy.Within), and made_by names its maker: the key, or the
// Direct turn, that made it. In this release every key is Direct, the
// person's: only a Direct maker (any key of the person's, or a Direct
// agent's turn) holds run.ActKeys, and a Copy or Sandbox turn makes no key,
// since a key is tied to no copy. A key made before 0.6.16 has no maker: it
// is the person's own, and stays Direct.
//
// Revoking a key revokes its tree: every key made below it, and the running
// turns those keys started, with every turn those turns asked for
// (queue.RevokeKeyTree).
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
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/redact"
	"github.com/staysup/agentbus/run"
)

// KeyStore keeps the person's API keys by hash. Control's is its queue
// (queue/keys.go).
type KeyStore interface {
	CreateKey(team, name string, signIn bool, mode, madeBy, keyHash string, now time.Time) (queue.Key, *queue.KeyRevoke, error)
	KeyByHash(keyHash string) (queue.Key, error)
	Keys(team string) ([]queue.Key, error)
	RevokeKey(team, id string, now time.Time) (queue.Key, error)
	RevokeKeyTree(team, id string, now time.Time) (queue.KeyRevoke, error)
	RevokeKeyTreeBy(team, id, by string, now time.Time) (queue.KeyRevoke, error)
	KeyUsed(id string, now time.Time) error
	// Live is the one answer to whether a key or turn is live: every link
	// of its maker chain is (queue.Live). KeyByHash and CreateKey ask it
	// inside; the door asks it for a turn's token.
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
	return gateway.PersonTokenPrefix + hex.EncodeToString(b), nil
}

// Fixed wording.
const (
	noKeysHere = "this service keeps no keys: it is not control"
	// keyNotMade: the record could not be written, so the key was not made.
	keyNotMade = "the key was not made: the record could not be written"
	// keyRevokedNotRecorded: the key is revoked, its record is missing.
	keyRevokedNotRecorded = "the key is revoked, but the record could not be written"
	// keyTreeHeld: revoked, and a message of its tree is with a working
	// turn's model, so it could not be stopped; the turn ids follow.
	keyTreeHeld = "the key and its tree are revoked and their turns stopped, but a message they sent is with a working turn's model now and could not be withdrawn; read each turn again: it becomes delivered, or runs as a turn you can stop: "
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
	{method: "POST", path: "/api/v0/keys", op: "createKey", action: run.ActKeys,
		at:      atNothing,
		tag:     "API keys",
		summary: "Create an API key",
		doc: "Make an API key, with a name. Every key has a policy, the same as its maker's or narrower, and in this release every key is direct: the person's authority. made_by names the key, or the Direct agent's turn, that made it, and revoking that maker, or any key above it, ends this key too. A key made by a turn keeps working after that turn stops or ends: only revoking a key above it ends it. " +
			"The reply holds its value this once; control keeps only its hash. Every call made with it is recorded under its name: by on what it applies, discards, updates or closes, key_name in from on the turns it starts, a key.created event, and a line in the service log. Its value never is. " +
			"Any key may call this, and a Direct agent's turn, which acts for the person; a Copy or Sandbox turn gets 403, since a key is tied to no copy. If the record cannot be written the key is not made: 500.",
		body: KeyRequest{},
		replies: []reply{ok(201, MadeKey{}, "Made. key is its value, this once."), badRequest,
			fail(403, "The caller's policy does not hold the key's: a Copy or Sandbox turn makes no key."),
			fail(409, "There are too many keys: 200 keys work. Revoke one first; a key below a revoked key counts for nothing."), noKeys, storeFailed},
		serve: plain((*API).createKey)},
	{method: "GET", path: "/api/v0/keys", op: "listKeys", action: run.ActKeys,
		at:      atNothing,
		tag:     "API keys",
		summary: "List API keys",
		doc: "The keys not revoked: id, name, policy, who made it (made_by), when made and when last used (to the minute). Never a value or a hash. " +
			"The cockpit's sign-ins are here too, named after the browser and the day (cockpit, Chrome, Dec 9): each one-time sign-in link makes one, and past 10 of them the one used longest ago is revoked. " +
			"Any key may call this, and a Direct agent's turn.",
		replies: []reply{ok(200, KeyList{}, "The keys."), noKeys, storeFailed},
		serve:   plain((*API).listKeys)},
	{method: "DELETE", path: "/api/v0/keys/{id}", op: "revokeKey", action: run.ActKeys,
		at:      atNothing,
		idDoc:   "An API key's id (key_ and 16 hex digits), from GET /api/v0/keys.",
		tag:     "API keys",
		summary: "Revoke an API key",
		doc: "Revoke an API key and its tree: from now it gets 401, its requests in flight (an event stream it opened) end, and sign-in codes it made trade for nothing. " +
			"Its tree goes with it: every key, sign-in code and turn below it (made_by, at any depth: made by it, by a Direct turn it started, by a key such a turn made, and so on, the cockpit's sign-ins made from its codes included) is refused at its next use, since a key, code or turn holds only while every key above it does. The turns of that tree still running, with every turn they asked for, heard back from, continued or had delivered, are stopped as POST /api/v0/turns/{id}/stop stops one. " +
			"A key may revoke itself. What was done stays in the record under each key's name, and one key.revoked event says who revoked this key. " +
			"Any key may be revoked, the one sending this and the last one included, so a leaked key can always be shut off. What stays: the machines it approved and the triggers it registered, and what its turns already did. After a leak, look for what the key did: the record names it on the turns it started and the keys it made, and the service log names it on every call it made. With every key revoked, run agentbus open on the machine: its sign-in link needs no key. No body is read. " +
			"Any key may call this, and a Direct agent's turn.",
		replies: []reply{fail(409, "Revoked, and its turns stopped, but a message its tree sent is being given to a working turn's model as a note and could not be withdrawn. error names each such turn; read it again with GET /api/v0/turns/{id}: it becomes delivered, or, released, ends cancelled with reason revoked and never runs."), {status: 204, doc: "Revoked.", empty: true}, fail(404, "No such key, or it is already revoked."),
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
	k, revoked, err := a.cfg.Keys.CreateKey(queue.DefaultTeam, name, signIn, keyPolicy.Mode, madeBy, HashOf(key), a.cfg.Now())
	if err != nil {
		return MadeKey{}, err
	}
	// A Direct agent that made it gets the value in a tool result: the record
	// hides it there (its prefix, and this process knows it).
	redact.Known.Pin(key)
	// A sign-in past the limit evicted the oldest sign-in key, with its
	// tree: every key of it is shut off as a revoke shuts them.
	var evicted []queue.Key
	if revoked != nil {
		evicted = append([]queue.Key{revoked.Key}, revoked.Below...)
	}
	for _, old := range evicted {
		a.keyUse.forget(old.ID)
		a.keyReqs.end(old.ID)
	}
	if revoked != nil {
		a.endRevokedTurns()
	}
	// A key is made only with its record: when the record cannot be
	// written, the new key is revoked again before anyone has its value
	// (found in review, 2026-12-09).
	// Only the evicted key is revoked; the keys below it stop working
	// through the walk (queue.Live), so the record names the one key.
	err = nil
	if revoked != nil {
		err = a.recordKey(event.Event{Kind: event.KeyRevoked, KeyID: revoked.Key.ID, KeyName: revoked.Key.Name},
			"key.revoked id=%s why=signin_limit", revoked.Key.ID)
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
	c := callerOf(r)
	made, err := a.makeKey(body.Name, false, c.actor(), c.Policy)
	switch {
	case errors.Is(err, errKeyWider):
		writeError(w, http.StatusForbidden, keyWiderThanMaker)
		return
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
	tree, err := a.cfg.Keys.RevokeKeyTreeBy(queue.DefaultTeam, id, callerRef(r), a.cfg.Now())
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
	// Shut off now, not later: its codes and its requests in flight end
	// with it (found in review, 2026-12-09), and so do those of every key
	// below it.
	keys := append([]queue.Key{tree.Key}, tree.Below...)
	for _, k := range keys {
		a.keyUse.forget(k.ID)
	}
	defer func() { // after the answer, when this request is one of them
		for _, k := range keys {
			a.keyReqs.end(k.ID)
		}
		a.endRevokedTurns()
	}()
	// The turns of its tree were stopped with the revoke, in its
	// transaction (queue.RevokeKeyTree). The keys stay revoked either way:
	// shutting a key off comes first.
	// Only this key is revoked: the keys, codes and turns below it are
	// refused at their next use, through the walk (queue.Live).
	by := jobs.EventBy(callerOf(r).actor())
	if a.recordKey(event.Event{Kind: event.KeyRevoked, KeyID: tree.Key.ID, KeyName: tree.Key.Name, By: by}, "key.revoked id=%s below=%d", tree.Key.ID, len(tree.Below)) != nil {
		writeError(w, http.StatusInternalServerError, keyRevokedNotRecorded)
		return
	}
	if len(tree.Held) > 0 {
		// A message its tree sent is with a working turn's model: it could
		// not be stopped. Say which, never a silent success.
		writeError(w, http.StatusConflict, keyTreeHeld+strings.Join(tree.Held, ", "))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// callerRef is r's caller as queue.Live reads it: the turn id for a turn
// token, else the API key id, else "" when no key or turn sent the request.
func callerRef(r *http.Request) string {
	c := callerOf(r)
	if c.Turn != "" {
		return c.Turn
	}
	return c.KeyID
}

// withLive runs write while holding the key store's write transaction, only if
// r's caller chain is live (queue.WithLive). Control wires Config.Keys and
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

// revoked reports whether r's caller chain is confirmed revoked.
func (a *API) revoked(r *http.Request) bool {
	ref := callerRef(r)
	return a.cfg.Keys != nil && ref != "" && errors.Is(a.cfg.Keys.Live(queue.DefaultTeam, ref), queue.ErrTreeRevoked)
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

// keyRequests are the requests in flight of each key and turn, so a revoke
// ends them: a stream (GET /api/v0/events) a key or descendant turn opened
// stops at once, not when its connection drops (found in review, 2026-12-09).
type keyRequests struct {
	mu    sync.Mutex
	next  int
	open  map[string]map[int]context.CancelFunc
	turns map[string]map[int]context.CancelFunc
}

// add enters a request of key id, ended by cancel; done takes it out.
func (k *keyRequests) add(id string, cancel context.CancelFunc) (done func()) {
	return k.addTo(&k.open, id, cancel)
}

// addTurn enters a request of turn id, ended by cancel; done takes it out.
func (k *keyRequests) addTurn(turn string, cancel context.CancelFunc) (done func()) {
	return k.addTo(&k.turns, turn, cancel)
}

func (k *keyRequests) addTo(m *map[string]map[int]context.CancelFunc, id string, cancel context.CancelFunc) (done func()) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if *m == nil {
		*m = map[string]map[int]context.CancelFunc{}
	}
	if (*m)[id] == nil {
		(*m)[id] = map[int]context.CancelFunc{}
	}
	n := k.next
	k.next++
	(*m)[id][n] = cancel
	return func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		delete((*m)[id], n)
		if len((*m)[id]) == 0 {
			delete(*m, id)
		}
	}
}

// end ends every request in flight of key id.
func (k *keyRequests) end(id string) {
	k.endFrom(&k.open, id)
}

// endTurn ends every request in flight of turn id.
func (k *keyRequests) endTurn(turn string) {
	k.endFrom(&k.turns, turn)
}

func (k *keyRequests) endFrom(m *map[string]map[int]context.CancelFunc, id string) {
	k.mu.Lock()
	cancels := (*m)[id]
	delete(*m, id)
	k.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// activeTurns snapshots the turn ids that currently have requests in flight.
func (k *keyRequests) activeTurns() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.turns) == 0 {
		return nil
	}
	out := make([]string, 0, len(k.turns))
	for turn := range k.turns {
		out = append(out, turn)
	}
	return out
}

// endRevokedTurns cancels every in-flight turn-token request whose maker chain
// is no longer live (for example an SSE stream a Direct turn opened before an
// ancestor key was revoked).
func (a *API) endRevokedTurns() {
	if a.cfg.Keys == nil {
		return
	}
	for _, turn := range a.keyReqs.activeTurns() {
		if a.cfg.Keys.Live(queue.DefaultTeam, turn) != nil {
			a.keyReqs.endTurn(turn)
		}
	}
}

// CallerNote is who a request came from, as the door resolved it, for the
// service log's line of the request: never a key's value, only its name,
// which control keeps.
type CallerNote struct {
	// Kind is person (an API key), agent (a turn's token), participant
	// (an external participant's credential), or "" when no
	// token was taken.
	Kind string
	// KeyName is the API key's name, for person.
	KeyName string
	// ParticipantName is the participant's name, for participant: its
	// own field, never the key's, because a participant is not a key.
	ParticipantName string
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
	if g.ParticipantID != "" {
		// An external participant's credential (participants.go): its own
		// kind and its own name, never masquerading as a key's.
		n.Kind, n.ParticipantName = event.ByParticipant, g.ParticipantName
		return
	}
	n.Kind, n.KeyName = event.ByPerson, g.KeyName
}
