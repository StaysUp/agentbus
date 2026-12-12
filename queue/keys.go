package queue

// API keys (0.6.15, his call 2026-12-09). Every key is the same kind: a name
// and the person's authority, no scopes. It is shown once, kept only as its
// hash, and revocable. Any key may be revoked, the first and the last
// included, so a leaked key can always be shut off (his call, 2026-12-09):
// agentbus open on the machine is the way back in. A revoked key's row
// stays, with when it was revoked: the record names it on what it did.
//
// The person's first key is made at setup, or, on an upgrade, is the main
// token the data folder kept before (cmd/agentbus, firstKey). Where the person
// keeps a key is theirs: AgentBus keeps no key's value.

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const keysSchema = `
-- An API key of the person's (keys.go). Only its hash is kept. signin marks
-- a key the cockpit's one-time sign-in made.
CREATE TABLE IF NOT EXISTS api_keys (
	id         TEXT PRIMARY KEY,
	team       TEXT NOT NULL REFERENCES teams(id),
	name       TEXT NOT NULL,
	signin     INTEGER NOT NULL DEFAULT 0,
	key_hash   TEXT NOT NULL UNIQUE,
	created    INTEGER NOT NULL,
	last_used  INTEGER,
	revoked    INTEGER
);
`

// MaxKeyName bounds a key's name, in bytes.
const MaxKeyName = 64

// MaxKeys bounds the keys not revoked at once, the sign-in's apart
// (MaxSignInKeys).
const MaxKeys = 200

// MaxSignInKeys bounds the keys the cockpit's sign-in made and not revoked:
// one more revokes the one of them used longest ago, so sign-ins never pile
// up. Every other key stays until the person revokes it.
const MaxSignInKeys = 10

var (
	// ErrKeyName: a name is empty, too long, or holds a character other than
	// a letter, a digit, a space or , . _ -.
	ErrKeyName = errors.New("queue: a key's name needs 1 to 64 letters, digits, spaces, commas, dots, dashes or underscores")
	// ErrTooManyKeys: MaxKeys keys are not revoked.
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
// ago is revoked in the same transaction, and revoked is it.
//
// maker is the id of the API key the new one is made through: the key that
// sent POST /api/v0/keys, or that made the sign-in code being traded; ""
// when no key did (up, agentbus open's socket, a Direct turn). The key is
// made only while maker is not revoked, checked in the same transaction as
// the insert: a revoke that lands while the request is in flight, after the
// door let it in, still wins (found in review, 2026-12-09).
func (q *Queue) CreateKey(team, name string, signIn bool, maker, keyHash string, now time.Time) (k Key, revoked *Key, err error) {
	if !ValidKeyName(name) {
		return Key{}, nil, ErrKeyName
	}
	if signInName(name) != signIn {
		if signIn {
			return Key{}, nil, ErrKeyName // a sign-in key always starts with the word
		}
		return Key{}, nil, ErrKeyNameReserved
	}
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return Key{}, nil, fmt.Errorf("queue: key id: %w", err)
	}
	k = Key{ID: "key_" + hex.EncodeToString(b), Name: name, Created: now.UTC()}
	err = q.tx(func(tx *sql.Tx) error {
		if maker != "" {
			var live int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM api_keys WHERE team = ? AND id = ? AND revoked IS NULL`, team, maker).Scan(&live); err != nil {
				return fmt.Errorf("queue: read keys: %w", err)
			}
			if live == 0 {
				return ErrMakerRevoked
			}
		}
		if signIn {
			var old Key
			var created int64
			err := tx.QueryRow(`SELECT id, name, created FROM api_keys WHERE team = ? AND signin = 1 AND revoked IS NULL
				AND (SELECT COUNT(*) FROM api_keys WHERE team = ? AND signin = 1 AND revoked IS NULL) >= ?
				ORDER BY COALESCE(last_used, created), created, id LIMIT 1`,
				team, team, MaxSignInKeys).Scan(&old.ID, &old.Name, &created)
			switch {
			case err == nil:
				if _, err := tx.Exec(`UPDATE api_keys SET revoked = ? WHERE id = ?`, nanos(now), old.ID); err != nil {
					return fmt.Errorf("queue: revoke key: %w", err)
				}
				old.Created = time.Unix(0, created).UTC()
				revoked = &old
			case !errors.Is(err, sql.ErrNoRows):
				return fmt.Errorf("queue: read keys: %w", err)
			}
		}
		// The sign-in's keys are bounded on their own (above), so a sign-in
		// never meets this limit: agentbus open works with MaxKeys others.
		var n int
		if !signIn {
			if err := tx.QueryRow(`SELECT COUNT(*) FROM api_keys WHERE team = ? AND signin = 0 AND revoked IS NULL`, team).Scan(&n); err != nil {
				return fmt.Errorf("queue: count keys: %w", err)
			}
		}
		if n >= MaxKeys {
			return ErrTooManyKeys
		}
		if _, err := tx.Exec(`INSERT INTO api_keys (id, team, name, signin, key_hash, created) VALUES (?, ?, ?, ?, ?, ?)`,
			k.ID, team, name, signIn, keyHash, nanos(now)); err != nil {
			return fmt.Errorf("queue: keep key: %w", err)
		}
		return nil
	})
	if err != nil {
		return Key{}, nil, err
	}
	return k, revoked, nil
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
	rows, err := q.db.Query(`SELECT key_hash FROM api_keys WHERE team = ?`, team)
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
	return q.key(`key_hash = ? AND revoked IS NULL`, keyHash)
}

func scanKey(sc interface{ Scan(...any) error }) (Key, error) {
	var k Key
	var created int64
	var used sql.NullInt64
	if err := sc.Scan(&k.ID, &k.Name, &created, &used); err != nil {
		return k, err
	}
	k.Created = time.Unix(0, created).UTC()
	if used.Valid {
		u := time.Unix(0, used.Int64).UTC()
		k.LastUsed = &u
	}
	return k, nil
}

func (q *Queue) key(where string, args ...any) (Key, error) {
	k, err := scanKey(q.db.QueryRow(`SELECT id, name, created, last_used FROM api_keys WHERE `+where, args...))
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
	rows, err := q.db.Query(`SELECT id, name, created, last_used FROM api_keys WHERE team = ? AND revoked IS NULL ORDER BY created, id`, team)
	if err != nil {
		return nil, fmt.Errorf("queue: list keys: %w", err)
	}
	defer rows.Close()
	out := []Key{}
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, fmt.Errorf("queue: list keys: %w", err)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// RevokeKey stops team's key id from working, whichever key it is. Its row
// stays. A key already revoked, or none of that id, is ErrNotFound.
func (q *Queue) RevokeKey(team, id string, now time.Time) (Key, error) {
	var k Key
	err := q.tx(func(tx *sql.Tx) error {
		var err error
		k, err = scanKey(tx.QueryRow(`SELECT id, name, created, last_used FROM api_keys WHERE id = ? AND team = ? AND revoked IS NULL`, id, team))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("queue: read key: %w", err)
		}
		if _, err := tx.Exec(`UPDATE api_keys SET revoked = ? WHERE id = ?`, nanos(now), id); err != nil {
			return fmt.Errorf("queue: revoke key: %w", err)
		}
		return nil
	})
	return k, err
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
