package queue

// API keys (0.6.15, his call 2026-12-09). They are one tree: each key names
// the key that made it (made_by), up to the root, which names none. The root
// is the person's first key. A revoke marks one key, and every key below it is
// refused from its next use (live.go). An agent's key is one of them, with the
// agent's id and no value (agents.go). Every key has a name and a policy
// (policy.Spec): its own narrowing of the key above it, changed by UpdateKey
// with the version it was read at (DESIGN_policy.md, sections 6 and 7). It is
// shown once, kept only as its hash, and revocable. Any key may be revoked, the first and the last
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
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
)

// keysSchema makes the keys' table.
const keysSchema = `
-- A key (keys.go). Only its value's hash is kept. key_hash is NULL for a key
-- with no value: an agent's, or a root nobody holds. signin marks a key the
-- cockpit's one-time sign-in made. policy is the key's own lines as JSON
-- (policy.Spec, SpecColumn), never the worked-out result, and version its
-- version. made_by is the key that made it, NULL for a root only. agent is the
-- agent whose key it is. by_turn is the turn that asked for it, when one did.
-- made_actor and revoked_actor are who did it, as the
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
	policy        TEXT NOT NULL,
	version       INTEGER NOT NULL DEFAULT 1,
	made_by       TEXT REFERENCES api_keys(id),
	by_turn       TEXT,
	agent         TEXT,
	made_actor    TEXT NOT NULL DEFAULT '',
	revoked_actor TEXT NOT NULL DEFAULT '',
	made_due      INTEGER,
	revoked_due   INTEGER,
	UNIQUE (id, agent),
	CHECK (agent IS NULL OR (key_hash IS NULL AND made_by IS NOT NULL AND signin = 0))
);
-- One row per change of a key's policy: the key.updated event the record gets
-- (due.go). was is the policy it replaced, so the first change keeps the lines
-- the key was made with. due is its mark, cleared once the record holds it.
CREATE TABLE IF NOT EXISTS key_changes (
	seq     INTEGER PRIMARY KEY AUTOINCREMENT,
	id      TEXT NOT NULL UNIQUE,
	key     TEXT NOT NULL REFERENCES api_keys(id),
	time    INTEGER NOT NULL,
	version INTEGER NOT NULL,
	policy  TEXT NOT NULL,
	was     TEXT NOT NULL,
	actor   TEXT NOT NULL DEFAULT '',
	due     INTEGER
);
CREATE INDEX IF NOT EXISTS key_changes_key ON key_changes(key, seq);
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
	// Policy is the key's own lines, as they were written; nil when they
	// cannot be read.
	Policy *policy.Spec `json:"policy,omitempty" doc:"The key's own policy: what it narrows of the key above it. allow absent keeps every line of that key; allow [] allows nothing. A request passes only if this key and every key above it (inherits) let it. Absent only when what is stored cannot be read: such a key allows nothing."`
	// Version is the policy's version, from 1.
	Version int `json:"version" doc:"The policy's version, from 1. PATCH /api/v0/keys/{id} sends the one it read."`
	// MadeBy is the key that made it: empty for the root only.
	MadeBy string `json:"made_by,omitempty" doc:"The key (key_...) that made it. For a key a Direct agent's turn made, that agent's key; for one a cockpit sign-in made, the key that made the sign-in. Absent for the root key only, the person's first key. Revoking a key ends every key made below it."`
	// Agent is the agent whose key it is (agents.go).
	Agent ids.AgentID `json:"agent,omitempty" doc:"For an agent's own key: the agent's id, or a harness's name for a turn that names no saved agent (claude, shell). Such a key is made with its agent and has no value: only the agent's turns act with it, and they may do what it may, less what their mode takes away. Absent for every other key."`
	// ByTurn is the turn that asked for it, "" for none.
	ByTurn string `json:"by_turn,omitempty" doc:"The agent's turn that asked for the key. Absent for a key a key made, and for an agent's own."`
	// SignIn marks a key the cockpit's sign-in made: it holds its maker's key
	// in a browser.
	SignIn bool `json:"signin,omitempty" doc:"True for a key the cockpit's sign-in made. It holds the key above it (made_by) in a browser and has no policy of its own, nor can it be given one: change that key's. What is made with it is made by that key, so signing in again ends nothing."`
	// Chain is the key's policy chain, the root first, read by the walk that
	// found it live (KeyByHash, Key). Never listed.
	Chain []policy.Link `json:"-"`
	// Acts is the key it acts with (actingKey): itself, or a sign-in's maker.
	// Read with Chain.
	Acts string `json:"-"`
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
// spec is its own lines, and each allow line must be covered by every key above
// it (*policy.Gap). A sign-in's key holds none of its own, whatever spec says.
// madeBy is who makes it: the key that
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
func (q *Queue) CreateKey(team, name string, signIn bool, spec policy.Spec, madeBy, keyHash string, now time.Time) (k Key, evicted *Key, err error) {
	return q.CreateKeyBy(team, name, signIn, spec, madeBy, keyHash, nil, now)
}

// CreateKeyBy is CreateKey with actor, who asks, as the record's by.
func (q *Queue) CreateKeyBy(team, name string, signIn bool, spec policy.Spec, madeBy, keyHash string, actor json.RawMessage, now time.Time) (k Key, evicted *Key, err error) {
	if !ValidKeyName(name) {
		return Key{}, nil, ErrKeyName
	}
	if signInName(name) != signIn {
		if signIn {
			return Key{}, nil, ErrKeyName // a sign-in key always starts with the word
		}
		return Key{}, nil, ErrKeyNameReserved
	}
	id, err := newKeyID()
	if err != nil {
		return Key{}, nil, err
	}
	k = Key{ID: id, Name: name, Created: now.UTC(), Version: 1, SignIn: signIn}
	if madeBy != "" && !isKey(madeBy) {
		k.ByTurn = madeBy
	}
	if signIn {
		spec = policy.Spec{}
	}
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
			return fmt.Errorf("%w: %w", ErrMakerRevoked, err) // it names the key that ended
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
		k.MadeBy, k.Policy = maker, &spec
		col, err := policyUnder(tx, team, maker, spec)
		if err != nil {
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
		if _, err := tx.Exec(`INSERT INTO api_keys (id, team, name, signin, key_hash, created, policy, made_by, by_turn, made_actor, made_due) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, `+nextDue+`)`,
			k.ID, team, name, signIn, keyHash, nanos(now), col, nullable(maker), nullable(k.ByTurn), string(actor)); err != nil {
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

// policyUnder is spec as the column of a key made below maker, or a *policy.Gap
// when a key up maker's chain does not cover a line of it: you hand down only
// what you have. It is read in the write's own transaction, so a narrowing that
// lands first wins.
func policyUnder(tx *sql.Tx, team, maker string, spec policy.Spec) (string, error) {
	chain, err := chainOf(tx, team, maker)
	if err != nil {
		return "", err
	}
	if gap := policy.Covered(chain, spec); gap != nil {
		return "", gap
	}
	return SpecColumn(spec)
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
	root, err := valuelessKeyTx(tx, "root key", "", "", policy.Root(), nil, now)
	if err != nil {
		return "", err
	}
	return root, builtInsTx(tx, root, true, now)
}

// liveKeys are team's sign-in keys (signIn) or other keys that work: not
// revoked, and live through the one walk (live), oldest used first, the
// order an eviction takes them in. An agent's key is not one: agents have a
// bound of their own. A key's making counts as its first use. Its last use
// is kept to the minute (KeyUsed), so its making is read to the minute too,
// and in a tie a key never used comes first: a key used in the minute the
// others were made was not used longer ago than they were made. Read at
// full time, its use sorted before them all, and an eleventh sign-in
// revoked the key in use.
func liveKeys(tx *sql.Tx, team string, signIn bool) ([]string, error) {
	rows, err := tx.Query(`SELECT id FROM api_keys WHERE team = ? AND signin = ? AND agent IS NULL AND revoked IS NULL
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
	// The same walk gives its policy chain.
	return q.withChain(DefaultTeam, k)
}

// Key is team's key id with its chain, or ErrNotFound when no live key has it.
func (q *Queue) Key(team, id string) (Key, error) {
	k, err := q.key(`team = ? AND id = ? AND revoked IS NULL`, team, id)
	if err != nil {
		return k, err
	}
	return q.withChain(team, k)
}

func (q *Queue) withChain(team string, k Key) (Key, error) {
	var err error
	if k.Chain, err = chainOf(q.rd, team, k.ID); errors.Is(err, ErrTreeRevoked) {
		return Key{}, ErrNotFound
	} else if err != nil {
		return Key{}, err
	}
	k.Acts = k.acting()
	return k, nil
}

func scanKey(sc interface{ Scan(...any) error }) (Key, error) {
	var k Key
	var created int64
	var used sql.NullInt64
	var madeBy, agent, byTurn sql.NullString
	var col string
	if err := sc.Scan(&k.ID, &k.Name, &created, &used, &col, &madeBy, &agent, &k.Version, &byTurn, &k.SignIn); err != nil {
		return k, err
	}
	k.Policy = specOfColumn(col)
	k.MadeBy, k.Agent, k.ByTurn = madeBy.String, ids.AgentID(agent.String), byTurn.String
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

var (
	// ErrNotAbove: a key's policy is changed by itself or by a key above it.
	ErrNotAbove = errors.New("queue: only the key itself or a key above it changes its policy")
	// ErrSignInKey: a sign-in's key has no policy to change (*SignInKeyPolicy).
	ErrSignInKey = errors.New("queue: a sign-in's key holds no policy of its own")
	// ErrRootKey: the root key's policy is changed by the root key alone.
	ErrRootKey = errors.New("queue: only the root key changes its own policy")
)

// KeyVersionError: a change named a version that is not the one in force,
// Version.
type KeyVersionError struct{ Version int }

func (e *KeyVersionError) Error() string {
	return fmt.Sprintf("queue: the key's policy is at version %d", e.Version)
}

// KeyWidens: a key asked for more than it holds now, for itself.
type KeyWidens struct{ Why string }

func (e *KeyWidens) Error() string { return "queue: " + e.Why }

// SignInKeyPolicy: a cockpit sign-in's key takes no policy, whoever asks. Holds
// is the key it holds in the browser, whose policy is the one to change.
type SignInKeyPolicy struct{ Holds string }

func (e *SignInKeyPolicy) Error() string { return ErrSignInKey.Error() }
func (e *SignInKeyPolicy) Unwrap() error { return ErrSignInKey }

// KeyName is the name of team's key id, a revoked one's too: a line may name a
// key by it, and the record names keys that have ended. ErrNotFound for none.
func (q *Queue) KeyName(team, id string) (string, error) {
	var name string
	err := q.rd.QueryRow(`SELECT name FROM api_keys WHERE team = ? AND id = ?`, team, id).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("queue: read key: %w", err)
	}
	return name, nil
}

// UpdateKey gives team's key id the policy spec, if it is still at version,
// asked by by, a key or a turn (DESIGN_policy.md, section 6), in one
// transaction. The key itself may only narrow (*KeyWidens). A key above it
// may set anything the keys above id cover (*policy.Gap), so it can give back
// what it took away. The root key changes its own as it likes. No other key
// changes it (ErrNotAbove, ErrRootKey).
//
// Its key.updated is due with it, one for each change (key_changes). actor is
// who asks, as the record's by.
func (q *Queue) UpdateKey(team, id, by string, version int, spec policy.Spec, actor json.RawMessage, now time.Time) (Key, error) {
	var out Key
	err := q.tx(func(tx *sql.Tx) error {
		if err := live(tx, team, []string{by}); err != nil {
			return err
		}
		acts, err := actingKey(tx, team, by)
		if err != nil {
			return err
		}
		out, err = scanKey(tx.QueryRow(`SELECT `+keyCols+` FROM api_keys WHERE team = ? AND id = ? AND revoked IS NULL`, team, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("queue: read key: %w", err)
		}
		chain, err := chainOf(tx, team, id)
		if errors.Is(err, ErrTreeRevoked) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if out.SignIn {
			// Whoever holds it acts as the key above it, so lines put here
			// would be theirs to take off, and would bind nothing they make.
			return &SignInKeyPolicy{Holds: out.MadeBy}
		}
		above := chain[:len(chain)-1]
		self := acts == id
		switch {
		case out.MadeBy == "" && !self:
			return ErrRootKey
		case !self && !slices.ContainsFunc(above, func(l policy.Link) bool { return l.Key == acts }):
			return ErrNotAbove
		}
		if out.Version != version {
			return &KeyVersionError{Version: out.Version}
		}
		if self && out.MadeBy != "" {
			if out.Policy == nil {
				return &KeyWidens{Why: "the key's policy cannot be read; a key above it sets a new one"}
			}
			if why := policy.Narrows(*out.Policy, spec); why != "" {
				return &KeyWidens{Why: why}
			}
		}
		if gap := policy.Covered(above, spec); gap != nil {
			return gap
		}
		if err := setLinesTx(tx, team, id, spec, actor, now); err != nil {
			return err
		}
		out.Policy, out.Version = &spec, version+1
		out.Chain = append(slices.Clone(above), policy.Link{Key: id, Spec: &spec})
		return nil
	})
	if err != nil {
		return Key{}, err
	}
	q.tell()
	return out, nil
}

// setLinesTx gives key id the lines spec, under its next version, with its
// key.updated due.
func setLinesTx(tx *sql.Tx, team, id string, spec policy.Spec, actor json.RawMessage, now time.Time) error {
	col, err := SpecColumn(spec)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO key_changes(id, key, time, version, policy, was, actor, due) SELECT ?, id, ?, version + 1, ?, policy, ?, `+nextDue+` FROM api_keys WHERE team = ? AND id = ?`,
		NewID("evt_"), nanos(now), col, string(actor), team, id); err != nil {
		return fmt.Errorf("queue: write key change: %w", err)
	}
	if _, err := tx.Exec(`UPDATE api_keys SET policy = ?, version = version + 1 WHERE team = ? AND id = ?`, col, team, id); err != nil {
		return fmt.Errorf("queue: write key: %w", err)
	}
	return nil
}

// MadeBelow is what a revoke of team's key id would end: the live keys below
// it, the agents' own among them (id itself too when it is one), oldest first, and the ons it or they
// registered, themselves or through a turn that acts with one of them.
func (q *Queue) MadeBelow(team, id string) (keys []Key, ons []On, err error) {
	all, err := q.Keys(team)
	if err != nil {
		return nil, nil, err
	}
	in := map[string]bool{id: true}
	for grew := true; grew; {
		grew = false
		for _, k := range all {
			if !in[k.ID] && in[k.MadeBy] {
				in[k.ID], grew = true, true
			}
		}
	}
	keys, ons = []Key{}, []On{}
	for _, k := range all {
		if in[k.ID] && (k.ID != id || k.Agent != "") {
			keys = append(keys, k)
		}
	}
	live, err := q.ListOns(team)
	if err != nil {
		return nil, nil, err
	}
	for _, on := range live {
		if !Delivers(on.Event) || on.Maker.Ref() == "" {
			continue
		}
		acts, err := actingKey(q.rd, team, on.Maker.Ref())
		if errors.Is(err, sql.ErrNoRows) {
			continue
		} else if err != nil {
			return nil, nil, err
		}
		if in[acts] {
			ons = append(ons, on)
		}
	}
	return keys, ons, nil
}

// openOfKeySQL reads a key's turns not over yet by the index on the key their
// job names (addColumns), which it must use: never a scan of the jobs.
var openOfKeySQL = `SELECT ` + jobCols + ` FROM jobs INDEXED BY jobs_maker_key
	WHERE json_extract(links, '$.key_id') = ? AND turn IS NOT NULL AND team = ? AND kind = '` + KindTurn + `' AND ended IS NULL
	ORDER BY created, rowid`

// OpenWork is the work team's key id is named on that is not over: the turns
// that run or wait, oldest first, and the live ons those turns registered.
// Nothing is stopped by reading it. A revoked key's is read too, since that
// is when a person looks for what to stop; found is false for an id no key
// ever had.
func (q *Queue) OpenWork(team, id string) (turns []Job, ons []On, found bool, err error) {
	turns, ons = []Job{}, []On{}
	if err := q.rd.QueryRow(`SELECT EXISTS(SELECT 1 FROM api_keys WHERE id = ? AND team = ?)`, id, team).Scan(&found); err != nil {
		return nil, nil, false, fmt.Errorf("queue: read key: %w", err)
	}
	if !found {
		return turns, ons, false, nil
	}
	rows, err := q.rd.Query(openOfKeySQL, id, team)
	if err != nil {
		return nil, nil, false, fmt.Errorf("queue: read jobs: %w", err)
	}
	of := map[string]bool{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			rows.Close()
			return nil, nil, false, fmt.Errorf("queue: read jobs: %w", err)
		}
		turns, of[j.Turn] = append(turns, j), true
	}
	if err := closeRows(rows); err != nil {
		return nil, nil, false, fmt.Errorf("queue: read jobs: %w", err)
	}
	if len(turns) == 0 {
		return turns, ons, true, nil
	}
	live, err := q.ListOns(team)
	if err != nil {
		return nil, nil, false, err
	}
	for _, on := range live {
		if Delivers(on.Event) && of[on.Maker.Turn] {
			ons = append(ons, on)
		}
	}
	return turns, ons, true, nil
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
const keyCols = `id, name, created, last_used, policy, made_by, agent, version, by_turn, signin`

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
