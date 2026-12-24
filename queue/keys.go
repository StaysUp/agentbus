package queue

// API keys (0.6.15, his call 2026-12-09). Every key has a name and a policy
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
-- a key the cockpit's one-time sign-in made. policy is the key's stored
-- policy (package policy) and made_by the key or turn that made it, NULL for
-- the person's own (addColumns gives a key made before 0.6.16 both: direct,
-- and NULL).
CREATE TABLE IF NOT EXISTS api_keys (
	id         TEXT PRIMARY KEY,
	team       TEXT NOT NULL REFERENCES teams(id),
	name       TEXT NOT NULL,
	signin     INTEGER NOT NULL DEFAULT 0,
	key_hash   TEXT NOT NULL UNIQUE,
	created    INTEGER NOT NULL,
	last_used  INTEGER,
	revoked    INTEGER,
	policy     TEXT NOT NULL DEFAULT 'direct',
	made_by    TEXT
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
	// MadeBy is the key or turn that made it: a key id, or the id of the
	// Direct turn whose token made it. Empty for the person's own: a key
	// made at setup, through agentbus open, or before 0.6.16.
	MadeBy string `json:"made_by,omitempty" doc:"The key (key_...) or the Direct agent's turn (t_...) that made it. Absent for the person's own keys. Revoking a key revokes every key made below it."`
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
// ago is revoked in the same transaction, and its tree's running work
// stopped (revokeTreeTx); revoked is what that did.
//
// mode is its policy (package policy). madeBy is the key or turn that makes
// it: the key that sent POST /api/v0/keys or made the sign-in code being
// traded, or the Direct turn whose token sent it; "" when the person does
// with no key (up, agentbus open's socket). A key that makes one must not be
// revoked, checked in the same transaction as the insert: a revoke that lands
// while the request is in flight, after the door let it in, still wins
// (found in review, 2026-12-09). A revoke of the turn's tree that lands
// first wins too: the turn's job is then cancelled (RevokeKey).
func (q *Queue) CreateKey(team, name string, signIn bool, mode, madeBy, keyHash string, now time.Time) (k Key, revoked *KeyRevoke, err error) {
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
	k = Key{ID: "key_" + hex.EncodeToString(b), Name: name, Created: now.UTC(), Policy: mode, MadeBy: madeBy}
	err = q.tx(func(tx *sql.Tx) error {
		if signIn {
			// The oldest live sign-in key goes when the live ones are at
			// the limit; a key below a revoked one holds no place.
			signIns, err := liveKeys(tx, team, true)
			if err != nil {
				return err
			}
			if len(signIns) >= MaxSignInKeys {
				old := signIns[0]
				// Its tree goes with it, as a revoke's does: the keys made
				// below it and the turns they hold (found in review,
				// 2026-12-10).
				tree, err := revokeTreeTx(tx, team, old, now)
				if err != nil {
					return err
				}
				revoked = &tree
			}
		}
		// Its maker is read after any eviction, in the same transaction, and
		// through the one walk (live): a maker an eviction just revoked, or
		// below one, makes nothing. Whatever this order, a key under a
		// revoked link is refused at every use (KeyByHash).
		if err := live(tx, team, []string{madeBy}); errors.Is(err, ErrTreeRevoked) {
			return ErrMakerRevoked
		} else if err != nil {
			return err
		}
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
		if _, err := tx.Exec(`INSERT INTO api_keys (id, team, name, signin, key_hash, created, policy, made_by) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			k.ID, team, name, signIn, keyHash, nanos(now), mode, nullable(madeBy)); err != nil {
			return fmt.Errorf("queue: keep key: %w", err)
		}
		return nil
	})
	if err != nil {
		return Key{}, nil, err
	}
	return k, revoked, nil
}

// liveKeys are team's sign-in keys (signIn) or other keys that work: not
// revoked, and live through the one walk (live), oldest used first, the
// order an eviction takes them in. A key's making counts as its first use.
// Its last use is kept to the minute (KeyUsed), so its making is read to the
// minute too, and in a tie a key never used comes first: a key used in the
// minute the others were made was not used longer ago than they were made.
// Read at full time, its use sorted before them all, and an eleventh
// sign-in revoked the key in use.
func liveKeys(tx *sql.Tx, team string, signIn bool) ([]string, error) {
	rows, err := tx.Query(`SELECT id FROM api_keys WHERE team = ? AND signin = ? AND revoked IS NULL
		ORDER BY COALESCE(last_used, created - created % ?), last_used IS NOT NULL, created, id`, team, signIn, int64(time.Minute))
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
	k, err := q.key(`key_hash = ? AND revoked IS NULL`, keyHash)
	if err != nil {
		return k, err
	}
	// Live only while every link of its maker chain is (live): a key below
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
	var madeBy sql.NullString
	if err := sc.Scan(&k.ID, &k.Name, &created, &used, &k.Policy, &madeBy); err != nil {
		return k, err
	}
	k.MadeBy = madeBy.String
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
	rows, err := q.db.Query(`SELECT `+keyCols+` FROM api_keys WHERE team = ? AND revoked IS NULL ORDER BY created, id`, team)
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
	// The keys that work: those whose maker chain is live (live).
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
	var k Key
	err := q.tx(func(tx *sql.Tx) error {
		var err error
		k, err = scanKey(tx.QueryRow(`SELECT `+keyCols+` FROM api_keys WHERE id = ? AND team = ? AND revoked IS NULL`, id, team))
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

// keyCols are the columns scanKey reads, in its order.
const keyCols = `id, name, created, last_used, policy, made_by`

// nullable is s as a column value: NULL when empty.
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// KeyRevoke is what revoking a key's tree did (RevokeKeyTree).
type KeyRevoke struct {
	// Key is the key revoked.
	Key Key
	// Below are the keys that stop working with it: every key whose made_by
	// chain leads to it. Their rows are not marked; the walk refuses them
	// (live.go).
	Below []Key
	// Stopped are the jobs of its tree that were not ended, stopped with the
	// revoke: the turns its keys started, and every turn those turns asked
	// for, heard back from or continued, at any depth.
	Stopped []string
	// Held are the turns of its tree that could not be stopped: messages a
	// working turn is giving its model as a note (ErrClaimed). Each becomes
	// delivered, or runs as a turn that can be stopped then.
	Held []string
}

// RevokeKeyTree revokes team's key id and stops the running work of its
// tree, in one transaction (his call, 2026-12-10). Only the one key is
// marked revoked: every key, code and job below it is refused at its next
// use because its maker chain reaches a revoked key (live.go). The tree is
// what stops with it, as an action: the turns its keys started (a job's
// links.key_id or links.made_by), the turns those turns asked for, heard
// back from (links.result_of), continued (links.retry) or delivered for
// (links.made_by), and every key any of them made (made_by), and so on down.
// Every turn of it not yet ended is stopped (cancelTx). A key already
// revoked, or none of that id, is ErrNotFound.
func (q *Queue) RevokeKeyTree(team, id string, now time.Time) (KeyRevoke, error) {
	return q.RevokeKeyTreeBy(team, id, "", now)
}

// RevokeKeyTreeBy is RevokeKeyTree asked by by, a key id (key_...) or turn
// id: checked in the same transaction before id is revoked, so a caller whose
// own chain was revoked first gets ErrTreeRevoked and revokes nothing.
// Revoking one's own live key still succeeds because by is checked first.
func (q *Queue) RevokeKeyTreeBy(team, id, by string, now time.Time) (KeyRevoke, error) {
	var out KeyRevoke
	err := q.tx(func(tx *sql.Tx) error {
		if err := live(tx, team, []string{by}); err != nil {
			return err
		}
		var err error
		out, err = revokeTreeTx(tx, team, id, now)
		return err
	})
	return out, err
}

// revokeTreeTx is RevokeKeyTree inside tx: the DELETE route's revoke and a
// sign-in's eviction of its oldest key (CreateKey) take the same tree.
// closeRows closes rows and says the iteration's own error too: Close can
// answer nil after a read that stopped early, and a revoke that commits on
// half its tree leaves the rest running with no retry (the key is gone).
func closeRows(rows *sql.Rows) error {
	iterErr := rows.Err()
	return errors.Join(iterErr, rows.Close())
}

func revokeTreeTx(tx *sql.Tx, team, id string, now time.Time) (KeyRevoke, error) {
	var out KeyRevoke
	var err error
	out.Key, err = scanKey(tx.QueryRow(`SELECT `+keyCols+` FROM api_keys WHERE id = ? AND team = ? AND revoked IS NULL`, id, team))
	if errors.Is(err, sql.ErrNoRows) {
		return out, ErrNotFound
	}
	if err != nil {
		return out, fmt.Errorf("queue: read key: %w", err)
	}
	// The keys below it stop working with it, through the walk; they are
	// named so the caller can end their requests in flight.
	rows, err := tx.Query(treeCTE+`SELECT `+keyCols+` FROM api_keys WHERE team = ?1 AND id != ?2 AND revoked IS NULL AND id IN (SELECT ref FROM tree) ORDER BY created, id`, team, id)
	if err != nil {
		return out, fmt.Errorf("queue: read key tree: %w", err)
	}
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			rows.Close()
			return out, fmt.Errorf("queue: read key tree: %w", err)
		}
		out.Below = append(out.Below, k)
	}
	if err := closeRows(rows); err != nil {
		return out, fmt.Errorf("queue: read key tree: %w", err)
	}
	if _, err := tx.Exec(`UPDATE api_keys SET revoked = ? WHERE team = ? AND id = ?`, nanos(now), team, id); err != nil {
		return out, fmt.Errorf("queue: revoke key: %w", err)
	}
	rows, err = tx.Query(treeCTE+`SELECT j.id, j.turn FROM tree t CROSS JOIN jobs j ON j.turn = t.ref AND j.team = ?1 AND j.ended IS NULL ORDER BY j.created, j.id`, team, id)
	if err != nil {
		return out, fmt.Errorf("queue: read jobs: %w", err)
	}
	type open struct{ job, turn string }
	var stop []open
	for rows.Next() {
		var o open
		if err := rows.Scan(&o.job, &o.turn); err != nil {
			rows.Close()
			return out, fmt.Errorf("queue: read jobs: %w", err)
		}
		stop = append(stop, o)
	}
	if err := closeRows(rows); err != nil {
		return out, fmt.Errorf("queue: read jobs: %w", err)
	}
	at := nanos(now)
	for _, o := range stop {
		switch err := cancelTx(tx, team, o.job, at); {
		case errors.Is(err, ErrClaimed):
			out.Held = append(out.Held, o.turn)
		case err != nil:
			return out, err
		default:
			out.Stopped = append(out.Stopped, o.job)
		}
	}
	return out, nil
}

// treeCTE is key ?2's tree, team ?1, as the recursive view tree(ref): the
// key, the keys it made, the turns it started (a job's links.key_id or
// links.made_by), the turns those asked for, heard back from, continued or
// had delivered (links.chain.by, result_of.turn, retry.of, made_by), the
// keys any of them made, and so on down. Revoked keys and ended turns are
// in it too, so a chain through them is still followed. UNION reads each
// ref once, so a loop ends. It is the down side of linkParents' links up
// (live.go), and needs no list of parameters, so a tree of any size reads
// in one query (found in review, 2026-12-12: SQLite caps a statement at
// 32,766 parameters). Each step is an index read (jobs_maker_*,
// api_keys_made_by): CROSS JOIN keeps the tree's row outside, which SQLite
// otherwise puts inside a scan of every job, a step per job per row.
const treeCTE = `WITH RECURSIVE tree(ref) AS (
	SELECT ?2
	UNION
	SELECT k.id FROM tree t CROSS JOIN api_keys k ON k.team = ?1 AND k.made_by = t.ref
	UNION
	SELECT j.turn FROM tree t CROSS JOIN jobs j ON json_extract(j.links, '$.key_id') = t.ref AND j.turn IS NOT NULL AND j.team = ?1
	UNION
	SELECT j.turn FROM tree t CROSS JOIN jobs j ON json_extract(j.links, '$.made_by') = t.ref AND j.turn IS NOT NULL AND j.team = ?1
	UNION
	SELECT j.turn FROM tree t CROSS JOIN jobs j ON json_extract(j.links, '$.chain.by') = t.ref AND j.turn IS NOT NULL AND j.team = ?1
	UNION
	SELECT j.turn FROM tree t CROSS JOIN jobs j ON json_extract(j.links, '$.result_of.turn') = t.ref AND j.turn IS NOT NULL AND j.team = ?1
	UNION
	SELECT j.turn FROM tree t CROSS JOIN jobs j ON json_extract(j.links, '$.retry.of') = t.ref AND j.turn IS NOT NULL AND j.team = ?1
) `
