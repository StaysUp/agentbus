package queue

// API keys (0.6.15, his call 2026-12-09). They are one tree: each key names
// the key that made it (made_by), up to the root, which names none. The root
// is the person's first key. A revoke marks one key, and every key below it is
// refused from its next use (live.go). An agent's key is one of them, with the
// agent's id and no value (agents.go). Every key has a name and a policy
// (0.6.16: Direct, the person's, for every key). It is shown once, kept only as its
// hash, and revocable. Any key may be revoked, the first and the last
// included, so a leaked key can always be shut off (his call, 2026-12-09):
// agentbus open on the machine is the way back in. A revoked key's row
// stays, with when it was revoked: the record names it on what it did.
//
// The person's first key is made at setup, or, on an upgrade, is the main
// token the data folder kept before (cmd/agentbus, firstKey). Where the person
// keeps a key is theirs: AgentBus keeps no key's value.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/staysup/agentbus/ids"
)

// KeysSchema makes the keys' table. The one-time upgrade (tools/upgrade073)
// makes it from this too.
const KeysSchema = `
-- A key (keys.go). Only its value's hash is kept. key_hash is NULL for a key
-- with no value: an agent's, or a root nobody holds. signin marks a key the
-- cockpit's one-time sign-in made. policy is the key's stored policy (package
-- policy). made_by is the key that made it, NULL for a root only. agent is the
-- agent whose key it is. made_actor and revoked_actor are who did it, as the
-- record's by; made_due and revoked_due mark an event the record is owed
-- (due.go).
CREATE TABLE IF NOT EXISTS api_keys (
	id            TEXT PRIMARY KEY,
	team          TEXT NOT NULL REFERENCES teams(id),
	name          TEXT NOT NULL,
	signin        INTEGER NOT NULL DEFAULT 0,
	key_hash      TEXT UNIQUE,
	created       INTEGER NOT NULL,
	last_used     INTEGER,
	revoked       INTEGER,
	policy        TEXT NOT NULL DEFAULT 'direct',
	made_by       TEXT REFERENCES api_keys(id),
	agent         TEXT,
	made_actor    TEXT NOT NULL DEFAULT '',
	revoked_actor TEXT NOT NULL DEFAULT '',
	made_due      INTEGER,
	revoked_due   INTEGER,
	UNIQUE (id, agent),
	CHECK (agent IS NULL OR (key_hash IS NULL AND made_by IS NOT NULL AND signin = 0))
);
`

// MaxKeyName bounds a key's name, in bytes.
const MaxKeyName = 64

// MaxKeys bounds the live keys at once (liveKeys), the sign-in's apart
// (MaxSignInKeys). A key below a revoked one holds no place.
const MaxKeys = 200

// MaxSignInKeys bounds the live keys the cockpit's sign-in made: one more
// revokes the live one of them used longest ago, so sign-ins never pile
// up. Every other key stays until the person revokes it.
const MaxSignInKeys = 10

var (
	// ErrKeyName: a name is empty, too long, or holds a character other than
	// a letter, a digit, a space or , . _ -.
	ErrKeyName = errors.New("queue: a key's name needs 1 to 64 letters, digits, spaces, commas, dots, dashes or underscores")
	// ErrTooManyKeys: MaxKeys keys are live.
	ErrTooManyKeys = errors.New("queue: too many keys; revoke one first")
	// ErrMakerRevoked: the key a new key is made through (directly, or by
	// the sign-in code it made) is revoked, or is no key.
	ErrMakerRevoked = errors.New("queue: the key this was asked through is revoked")
	// ErrKeyNameReserved: a name the cockpit's sign-in keys use
	// (SignInKeyWord), asked for a key the sign-in did not make.
	ErrKeyNameReserved = errors.New("queue: names that start with cockpit are for the cockpit's sign-in keys")
)

// SignInKeyWord starts the name of every key the cockpit's sign-in makes
// ("cockpit, Chrome, Dec 9"), and of no other: a key made another way
// cannot pass for a browser's sign-in in the person's list (found in
// review, 2026-12-09).
const SignInKeyWord = "cockpit"

// signInName says name starts with SignInKeyWord as a word of its own, in
// any case: "cockpit", "Cockpit, Dec 9", "cockpit Chrome". "cockpits" and
// "cockpit-ops" are other words.
func signInName(name string) bool {
	if len(name) < len(SignInKeyWord) || !strings.EqualFold(name[:len(SignInKeyWord)], SignInKeyWord) {
		return false
	}
	rest := name[len(SignInKeyWord):]
	return rest == "" || rest[0] == ',' || rest[0] == ' '
}

// Key is an API key as it is listed: never its value or its hash.
type Key struct {
	ID       string     `json:"id" doc:"The key's id (key_ and 16 hex digits). DELETE /api/v0/keys/{id} revokes it."`
	Name     string     `json:"name" doc:"The name it was made with. The record names it on everything done with it."`
	Created  time.Time  `json:"created" doc:"When it was made."`
	LastUsed *time.Time `json:"last_used,omitempty" doc:"When it was last used, to the minute. Absent if it was never used."`
	// Policy is the key's stored policy (package policy): direct for every
	// key of the person's. A key made before 0.6.16 is direct.
	Policy string `json:"policy" doc:"What the key may do: direct, the person's policy, for every key of the person's. A key is made with its maker's policy, never a wider one."`
	// MadeBy is the key that made it: empty for the root only.
	MadeBy string `json:"made_by,omitempty" doc:"The key (key_...) that made it. For a key a Direct agent's turn made, that agent's key; for one a cockpit sign-in made, the key that made the sign-in. Absent for the root key only, the person's first key. Revoking a key ends every key made below it."`
	// Agent is the agent whose key it is (agents.go).
	Agent ids.AgentID `json:"agent,omitempty" doc:"For an agent's own key: the agent's id, or a harness's name for a turn that names no saved agent (claude, shell). Such a key is made with its agent and has no value: only the agent's turns act with it, and its agent's mode decides what they may do. Absent for every other key."`
}

// ValidKeyName says name may name a key: what the service log and the record
// may hold as it is.
func ValidKeyName(name string) bool {
	if name == "" || len(name) > MaxKeyName || !utf8.ValidString(name) || strings.TrimSpace(name) != name {
		return false
	}
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != ' ' && r != '.' && r != ',' && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

// CreateKey keeps a new key of team by its hash. signIn marks a key the
// cockpit's sign-in made: past MaxSignInKeys of them, the one used longest
// ago is revoked in the same transaction, and evicted is that one.
//
// mode is its policy (package policy). madeBy is who makes it: the key that
// sent POST /api/v0/keys or made the sign-in code being traded, or the Direct
// turn whose token sent it; "" when the person does with no key (up, agentbus
// open's socket). The key's made_by is that caller's acting key (actingKey).
// It must not be ended, checked in the same transaction as the insert: a
// revoke that lands while the request is in flight, after the door let it in,
// still wins (found in review, 2026-12-09).
//
// The first key is the root. A sign-in the person makes with no key, when the
// root was revoked, gets a new root above it: agentbus open on the machine is
// the way back in.
//
// Its key.created is due with it (due.go), as every key's is.
func (q *Queue) CreateKey(team, name string, signIn bool, mode, madeBy, keyHash string, now time.Time) (k Key, evicted *Key, err error) {
	return q.CreateKeyBy(team, name, signIn, mode, madeBy, keyHash, nil, now)
}

// CreateKeyBy is CreateKey with actor, who asks, as the record's by.
func (q *Queue) CreateKeyBy(team, name string, signIn bool, mode, madeBy, keyHash string, actor json.RawMessage, now time.Time) (k Key, evicted *Key, err error) {
	if !ValidKeyName(name) {
		return Key{}, nil, ErrKeyName
	}
	if signInName(name) != signIn {
		if signIn {
			return Key{}, nil, ErrKeyName // a sign-in key always starts with the word
		}
		return Key{}, nil, ErrKeyNameReserved
	}
	id, err := NewKeyID()
	if err != nil {
		return Key{}, nil, err
	}
	k = Key{ID: id, Name: name, Created: now.UTC(), Policy: mode}
	err = q.tx(func(tx *sql.Tx) error {
		if signIn {
			// The oldest live sign-in key goes when the live ones are at
			// the limit; a key below a revoked one holds no place.
			signIns, err := liveKeys(tx, team, true)
			if err != nil {
				return err
			}
			if len(signIns) >= MaxSignInKeys {
				old, err := revokeTx(tx, team, signIns[0], nil, now)
				if err != nil {
					return err
				}
				evicted = &old
			}
		}
		// Its maker is read after any eviction, in the same transaction, and
		// through the one walk (live): a maker an eviction just revoked, or
		// below one, makes nothing. Whatever this order, a key under a
		// revoked link is refused at every use (KeyByHash).
		maker, err := actingKey(tx, team, madeBy)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMakerRevoked
		} else if err != nil {
			return err
		}
		if err := live(tx, team, []string{madeBy, maker}); errors.Is(err, ErrTreeRevoked) {
			return ErrMakerRevoked
		} else if err != nil {
			return err
		}
		if maker == "" && madeBy != "" {
			return ErrMakerRevoked // a turn no job holds makes nothing
		}
		if maker == "" && signIn {
			if maker, err = newRootTx(tx, now); err != nil {
				return err
			}
		}
		k.MadeBy = maker
		// The sign-in's keys are bounded on their own (above), so a sign-in
		// never meets this limit: agentbus open works with MaxKeys others.
		// Only live keys count: a key below a revoked one works nowhere, so
		// it holds no place (found in review, 2026-12-12).
		if !signIn {
			others, err := liveKeys(tx, team, false)
			if err != nil {
				return err
			}
			if len(others) >= MaxKeys {
				return ErrTooManyKeys
			}
		}
		if _, err := tx.Exec(`INSERT INTO api_keys (id, team, name, signin, key_hash, created, policy, made_by, made_actor, made_due) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, `+nextDue+`)`,
			k.ID, team, name, signIn, keyHash, nanos(now), mode, nullable(maker), string(actor)); err != nil {
			return fmt.Errorf("queue: keep key: %w", err)
		}
		if maker == "" {
			return builtInsTx(tx, k.ID, true, now)
		}
		return nil
	})
	if err != nil {
		return Key{}, nil, err
	}
	q.tell()
	return k, evicted, nil
}

// rootOf is team's live root key: the one key made by none. "" when there is
// none yet, or it was revoked.
func rootOf(db rowReader, team string) (string, error) {
	var id string
	err := db.QueryRow(`SELECT id FROM api_keys WHERE team = ? AND made_by IS NULL AND revoked IS NULL ORDER BY created, id LIMIT 1`, team).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("queue: read key: %w", err)
	}
	return id, nil
}

// newRootTx makes a root that has no value, in place of one that was
// revoked. The built-in agents the old root took with it get new keys below
// it; the person's agents stay ended.
func newRootTx(tx *sql.Tx, now time.Time) (string, error) {
	root, err := valuelessKeyTx(tx, "root key", "", "", nil, now)
	if err != nil {
		return "", err
	}
	return root, builtInsTx(tx, root, true, now)
}

// liveKeys are team's sign-in keys (signIn) or other keys that work: not
// revoked, and live through the one walk (live), oldest used first, the
// order an eviction takes them in. An agent's key is not one: agents have a
// bound of their own.
func liveKeys(tx *sql.Tx, team string, signIn bool) ([]string, error) {
	rows, err := tx.Query(`SELECT id FROM api_keys WHERE team = ? AND signin = ? AND agent IS NULL AND revoked IS NULL
		ORDER BY COALESCE(last_used, created), created, id`, team, signIn)
	if err != nil {
		return nil, fmt.Errorf("queue: read keys: %w", err)
	}
	var all []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("queue: read keys: %w", err)
		}
		all = append(all, id)
	}
	if err := closeRows(rows); err != nil {
		return nil, fmt.Errorf("queue: read keys: %w", err)
	}
	var out []string
	for _, id := range all {
		switch err := live(tx, team, []string{id}); {
		case errors.Is(err, ErrTreeRevoked):
		case err != nil:
			return nil, err
		default:
			out = append(out, id)
		}
	}
	return out, nil
}

// HasKeys says team has ever had a key, revoked or not: false only before
// its first key is made.
func (q *Queue) HasKeys(team string) (bool, error) {
	var n int
	if err := q.db.QueryRow(`SELECT COUNT(*) FROM api_keys WHERE team = ?`, team).Scan(&n); err != nil {
		return false, fmt.Errorf("queue: count keys: %w", err)
	}
	return n > 0, nil
}

// KeyHashes are the hashes of every key team ever had, revoked or not: a
// start pins them for redaction (cmd/agentbus, pinKeyHashes).
func (q *Queue) KeyHashes(team string) ([]string, error) {
	rows, err := q.db.Query(`SELECT key_hash FROM api_keys WHERE team = ? AND key_hash IS NOT NULL`, team)
	if err != nil {
		return nil, fmt.Errorf("queue: read keys: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, fmt.Errorf("queue: read keys: %w", err)
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("queue: read keys: %w", err)
	}
	return out, nil
}

// KeyByHash is the key not revoked whose hash this is, or ErrNotFound.
func (q *Queue) KeyByHash(keyHash string) (Key, error) {
	k, err := q.key(`key_hash = ? AND revoked IS NULL`, keyHash)
	if err != nil {
		return k, err
	}
	// Live only while every key above it is (live): a key below
	// a revoked one is refused here, at its use, however it was made.
	switch err := q.Live(DefaultTeam, k.ID); {
	case errors.Is(err, ErrTreeRevoked):
		return Key{}, ErrNotFound
	case err != nil:
		return Key{}, err
	}
	return k, nil
}

func scanKey(sc interface{ Scan(...any) error }) (Key, error) {
	var k Key
	var created int64
	var used sql.NullInt64
	var madeBy, agent sql.NullString
	if err := sc.Scan(&k.ID, &k.Name, &created, &used, &k.Policy, &madeBy, &agent); err != nil {
		return k, err
	}
	k.MadeBy, k.Agent = madeBy.String, ids.AgentID(agent.String)
	k.Created = time.Unix(0, created).UTC()
	if used.Valid {
		u := time.Unix(0, used.Int64).UTC()
		k.LastUsed = &u
	}
	return k, nil
}

func (q *Queue) key(where string, args ...any) (Key, error) {
	k, err := scanKey(q.rd.QueryRow(`SELECT `+keyCols+` FROM api_keys WHERE `+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return k, ErrNotFound
	}
	if err != nil {
		return k, fmt.Errorf("queue: read key: %w", err)
	}
	return k, nil
}

// Keys are team's keys not revoked, oldest first.
func (q *Queue) Keys(team string) ([]Key, error) {
	rows, err := q.db.Query(`SELECT `+keyCols+` FROM api_keys WHERE team = ? AND revoked IS NULL ORDER BY created, rowid`, team)
	if err != nil {
		return nil, fmt.Errorf("queue: list keys: %w", err)
	}
	defer rows.Close()
	var all []Key
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, fmt.Errorf("queue: list keys: %w", err)
		}
		all = append(all, k)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("queue: list keys: %w", err)
	}
	// The keys that work: those that are live (live).
	out := []Key{}
	for _, k := range all {
		switch err := q.Live(team, k.ID); {
		case errors.Is(err, ErrTreeRevoked):
		case err != nil:
			return nil, err
		default:
			out = append(out, k)
		}
	}
	return out, nil
}

// RevokeKey stops team's key id from working, whichever key it is. Its row
// stays. A key already revoked, or none of that id, is ErrNotFound.
func (q *Queue) RevokeKey(team, id string, now time.Time) (Key, error) {
	return q.RevokeKeyBy(team, id, "", nil, now)
}

// RevokeKeyBy is RevokeKey asked by by, a key id or turn id: checked in the
// same transaction before id is revoked, so a caller whose own key was revoked
// first gets ErrTreeRevoked and revokes nothing. Revoking one's own live key
// still succeeds, because by is checked first. actor is who asks, as the
// record's by.
//
// A revoke marks the one key and does nothing else. It and every key below it
// are refused from their next use, because their chain reaches it (live.go).
// Running turns finish.
func (q *Queue) RevokeKeyBy(team, id, by string, actor json.RawMessage, now time.Time) (Key, error) {
	var k Key
	err := q.tx(func(tx *sql.Tx) error {
		if err := live(tx, team, []string{by}); err != nil {
			return err
		}
		var err error
		k, err = revokeTx(tx, team, id, actor, now)
		return err
	})
	if err == nil {
		q.tell()
	}
	return k, err
}

// revokeTx marks key id revoked, and its key.revoked due.
func revokeTx(tx *sql.Tx, team, id string, actor json.RawMessage, now time.Time) (Key, error) {
	k, err := scanKey(tx.QueryRow(`SELECT `+keyCols+` FROM api_keys WHERE id = ? AND team = ? AND revoked IS NULL`, id, team))
	if errors.Is(err, sql.ErrNoRows) {
		return k, ErrNotFound
	}
	if err != nil {
		return k, fmt.Errorf("queue: read key: %w", err)
	}
	if _, err := tx.Exec(`UPDATE api_keys SET revoked = ?, revoked_actor = ?, revoked_due = `+nextDue+` WHERE id = ?`, nanos(now), string(actor), id); err != nil {
		return k, fmt.Errorf("queue: revoke key: %w", err)
	}
	return k, nil
}

// KeyUsed notes that key id was used at now, to the minute.
func (q *Queue) KeyUsed(id string, now time.Time) error {
	at := now.UTC().Truncate(time.Minute)
	_, err := q.db.Exec(`UPDATE api_keys SET last_used = ? WHERE id = ? AND revoked IS NULL AND (last_used IS NULL OR last_used < ?)`,
		nanos(at), id, nanos(at))
	if err != nil {
		return fmt.Errorf("queue: note key use: %w", err)
	}
	return nil
}

// keyCols are the columns scanKey reads, in its order.
const keyCols = `id, name, created, last_used, policy, made_by, agent`

// nullable is s as a column value: NULL when empty.
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// closeRows closes rows and says the iteration's own error too: Close can
// answer nil after a read that stopped early.
func closeRows(rows *sql.Rows) error {
	iterErr := rows.Err()
	return errors.Join(iterErr, rows.Close())
}
