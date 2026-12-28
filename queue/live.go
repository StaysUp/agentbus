package queue

// Whether a key is live: the one answer, here (his rule, 2026-12-10; keys only
// since 0.7.3, DESIGN_policy.md section 5).
//
// A key is live only while every key above it is: the key that made it
// (made_by), and so on up to the root. It is checked when the key is used, so
// a revoke marks one key, and that key and every key below it are refused from
// their next use.
//
// A turn acts with one key: its agent's (Spec.AgentKey). The key that asked for
// it is checked once, as the ask is made (createAt). After that it is a name in
// the record (Links.KeyID), and nothing decides by it.
//
// So what uses a key is: a request with it (KeyByHash); an ask made with it, or
// by a turn of the agent that acts with it, and the turn that ask makes, for its
// own agent's key (createAt); a runner taking a turn, a note offered and a turn
// continued, for the agent's key only (jobLive, retry.go); and a delivery, for
// the key of whoever made the on. A folder job, such as an apply, acts with no
// agent. An API key that asked for it is checked again when it is taken; a turn's
// agent's key is checked as the turn asks, as for all it asks (askLive).
//
// A turn that runs has used its key already. It finishes, and its own calls
// keep working until it ends: its token ends with it (jobs/tokens.go). So a
// turn as a caller is not walked here. What it makes that outlives it is
// another use: a turn it asks for, a command, a folder job, a key or an agent.
//
// What it may do is its agent's key's lines and those of every key above it
// (Chain). Start pins them on the attempt, so a turn keeps the lines it started
// with, and a change of a key reaches its agent's next turn.
//
// Prior art: a macaroon, a Biscuit token and a UCAN hold only while every
// link of their delegation chain holds, checked at use.
//
// Cost: one point read by primary key per key up the chain, each read once.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/staysup/agentbus/policy"
)

// ErrTreeRevoked: the key, or one above it, is revoked. The error that says
// so names the key: KeyEnded.
var ErrTreeRevoked = errors.New("queue: a key this work needs has ended")

// KeyEnded is ErrTreeRevoked with the key that ended: the revoked one, which
// may be above the key that was used.
type KeyEnded struct {
	ID, Name string
}

func (e *KeyEnded) Error() string { return "queue: " + e.Why() }

// Why says it in words fit for the person.
func (e *KeyEnded) Why() string {
	if e.Name == "" {
		return "the key " + e.ID + " has ended"
	}
	return "the key " + e.ID + " (" + e.Name + ") has ended"
}

// endedWhy is why err, an ErrTreeRevoked, refused work, in words fit for the
// person: it names the key that ended.
func endedWhy(err error) string {
	var e *KeyEnded
	if errors.As(err, &e) {
		return e.Why()
	}
	return "the key this work acts with has ended"
}

// Is says a KeyEnded is ErrTreeRevoked.
func (e *KeyEnded) Is(target error) bool { return target == ErrTreeRevoked }

// rowReader is a *sql.DB or a *sql.Tx.
type rowReader interface {
	QueryRow(query string, args ...any) *sql.Row
}

// Live says ErrTreeRevoked (a KeyEnded) when key ref, or one above it, is
// revoked. It reads through the readers (readsOffTheWriter): a revoke is seen
// once it commits, and the check never waits in the writer's line.
func (q *Queue) Live(team, ref string) error { return live(q.rd, team, []string{ref}) }

// WithLive runs fn while holding the queue's write transaction, only if key ref
// is live (empty, or a turn's id, always passes). Because the queue's
// transactions take the immediate write lock on its one connection, no revoke
// can commit between the check and fn returning, so a write to another store
// inside fn is atomic against revocation. Keep fn short (it shares the queue's
// single writer connection with other calls) and never call back into the
// queue from fn.
func (q *Queue) WithLive(team, ref string, fn func() error) error {
	if ref == "" {
		return fn()
	}
	return q.tx(func(tx *sql.Tx) error {
		if err := live(tx, team, []string{ref}); err != nil {
			return err
		}
		return fn()
	})
}

// live walks up from the keys in refs, and says KeyEnded at the first revoked
// one. A key no row holds has ended too. A ref that is no key, a running
// turn's id, is passed over.
func live(db rowReader, team string, refs []string) error {
	seen := map[string]bool{}
	for _, ref := range refs {
		if _, err := walkUp(db, team, ref, seen); err != nil {
			return err
		}
	}
	return nil
}

// isKey says ref is a key's id, and not a turn's.
func isKey(ref string) bool { return strings.HasPrefix(ref, "key_") }

// walkUp is the one walk up a key's makers: live asks it, and chainOf reads
// each key's lines from it, so what says a key works and what says what it may
// do are the same read. It gives the links it read, key's own first, and stops
// at one in seen.
func walkUp(db rowReader, team, key string, seen map[string]bool) (up []policy.Link, err error) {
	for isKey(key) && !seen[key] {
		seen[key] = true
		var revoked bool
		var name, col string
		var madeBy sql.NullString
		err := db.QueryRow(liveKeySQL, team, key).Scan(&revoked, &name, &madeBy, &col)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return nil, &KeyEnded{ID: key}
		case err != nil:
			return nil, fmt.Errorf("queue: read key: %w", err)
		case revoked:
			return nil, &KeyEnded{ID: key, Name: name}
		}
		up = append(up, policy.Link{Key: key, Spec: specOfColumn(col)})
		key = madeBy.String
	}
	return up, nil
}

const liveKeySQL = `SELECT revoked IS NOT NULL, name, made_by, policy FROM api_keys WHERE team = ? AND id = ?`

// chainOf is key's policy chain as it is now, the root first; a KeyEnded when
// it, or a key above it, is revoked. No key is no chain, which policy.Decide
// refuses.
func chainOf(db rowReader, team, key string) ([]policy.Link, error) {
	up, err := walkUp(db, team, key, map[string]bool{})
	slices.Reverse(up)
	return up, err
}

// Chain is the policy chain ref acts under, a key's id or a turn's, the root
// first. A key's is its own and that of every key above it. A turn's is its
// agent's key's: as it was when the turn started, while the turn runs, and
// before that as it is now.
func (q *Queue) Chain(team, ref string) ([]policy.Link, error) {
	if ref == "" || isKey(ref) {
		return chainOf(q.rd, team, ref)
	}
	if chain, err := pinned(q.rd, team, ref); err != nil || len(chain) > 0 {
		return chain, err
	}
	key, err := keyOfTurn(q.rd, team, ref)
	if err != nil {
		return nil, err
	}
	return chainOf(q.rd, team, key)
}

// pinned is the chain turn started with, while its attempt runs; none for a
// turn that is not running, or that pinned nothing.
func pinned(db rowReader, team, turn string) ([]policy.Link, error) {
	var raw sql.NullString
	err := db.QueryRow(pinnedSQL, team, turn).Scan(&raw)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("queue: read attempt: %w", err)
	case !raw.Valid || raw.String == "":
		return nil, nil
	}
	var chain []policy.Link
	if err := json.Unmarshal([]byte(raw.String), &chain); err != nil || len(chain) == 0 {
		// Lines that cannot be read allow nothing, as a key's (specOfColumn);
		// never the key's lines as they are now.
		return []policy.Link{{Key: "turn_start"}}, nil
	}
	return chain, nil
}

const pinnedSQL = `SELECT a.lines FROM jobs j JOIN attempts a ON a.id = j.attempt WHERE j.team = ? AND j.turn = ? AND a.state = 'running'`

// pinLines pins on attempt the lines the turn of job j starts with, in the
// transaction that starts it, and answers them. live is false when the key it
// acts with ended since it was taken: nothing is pinned, and the turn must not
// run.
func pinLines(tx *sql.Tx, j Job, attempt string) (chain []policy.Link, live bool, err error) {
	chain, err = chainOf(tx, j.Team, j.Spec.AgentKey)
	if errors.Is(err, ErrTreeRevoked) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	b, err := json.Marshal(chain)
	if err != nil {
		return nil, false, fmt.Errorf("queue: write attempt: %w", err)
	}
	if _, err := tx.Exec(`UPDATE attempts SET lines = ? WHERE id = ?`, string(b), attempt); err != nil {
		return nil, false, fmt.Errorf("queue: write attempt: %w", err)
	}
	return chain, true, nil
}

// onMayStart is why an on of maker may not start a turn on spec's agent, or
// "": the check POST /api/v0/turns makes for its caller, asked with the on's
// own key: the one that registered it, or its turn's agent's. An on of nobody
// has no lines to ask by.
func (q *Queue) onMayStart(team string, maker Maker, spec Spec) (string, error) {
	if maker.Ref() == "" {
		return "", nil
	}
	key, err := actingKey(q.rd, team, maker.Ref())
	if err != nil || key == "" {
		return "", err
	}
	chain, err := chainOf(q.rd, team, key)
	if errors.Is(err, ErrTreeRevoked) {
		return endedWhy(err) + ", so the result was not delivered", nil
	}
	if err != nil {
		return "", err
	}
	name := spec.AgentName
	if name == "" {
		name = agentOfSpec(spec)
	}
	if d := policy.Decide(chain, policy.Ask{Action: "startTurn", On: policy.Named(policy.Agent, name)}); !d.Allow {
		return "the policy refuses startTurn: " + d.Rule, nil
	}
	return "", nil
}

// specOfColumn is a key's own lines as its policy column holds them, written
// by SpecColumn. Text that is no policy is nil: lines that cannot be read,
// which allow nothing.
func specOfColumn(col string) *policy.Spec {
	s, err := ColumnSpec(col)
	if err != nil {
		return nil
	}
	return &s
}

// ColumnSpec reads what SpecColumn wrote; the one-time upgrade reads the keys'
// lines with it.
func ColumnSpec(col string) (policy.Spec, error) {
	var s policy.Spec
	err := json.Unmarshal([]byte(col), &s)
	return s, err
}

// SpecColumn is spec as a key's policy column holds it, the one way a policy is
// kept. The one-time upgrade writes a key's with it.
func SpecColumn(spec policy.Spec) (string, error) {
	b, err := json.Marshal(spec)
	if err != nil {
		return "", fmt.Errorf("queue: key policy: %w", err)
	}
	return string(b), nil
}

// linkKeys are the keys that ask for work with links l: the API key the person
// asked with, the key that made the on that delivers it, and the key that asked
// for a folder job. A turn that asks is askerKey's.
func linkKeys(l Links) []string {
	up := []string{l.KeyID, l.MadeBy}
	if l.ApplyBy != nil {
		up = append(up, l.ApplyBy.KeyID)
	}
	return up
}

// askLive is the one check of who asks for the work with links l, made as it is
// asked: the keys that ask (linkKeys), and the key of the agent whose turn does
// (askerKey), which it answers. It says KeyEnded when one has ended.
func askLive(db rowReader, team string, l Links) (asker string, err error) {
	if asker, err = askerKey(db, team, l); err != nil {
		return "", err
	}
	return asker, live(db, team, append(linkKeys(l), asker))
}

// askerKey is the key of the agent whose turn asks for the work with links l,
// a folder job too, or made the on that delivers it; "" when no turn does. A
// retry is asked by no turn.
func askerKey(db rowReader, team string, l Links) (string, error) {
	turn := askerTurn(l)
	if turn == "" {
		return "", nil
	}
	return keyOfTurn(db, team, turn)
}

// askerTurn is that turn; "" when no turn asks.
func askerTurn(l Links) string {
	turn := ""
	switch {
	case l.Retry != nil:
	case l.MadeBy != "":
		turn = l.MadeBy
	case l.ApplyBy != nil:
		turn = l.ApplyBy.Turn
	case l.Chain != nil:
		turn = l.Chain.By
	}
	if isKey(turn) {
		return ""
	}
	return turn
}

// actsForAgent says a job of kind runs with an agent's key: a turn, and a
// command a turn handed over.
func actsForAgent(kind string) bool { return kind == KindTurn || kind == KindExec }

// jobLive says why job id of team may not run now: a KeyEnded when the key it
// acts with has ended, or nil. That is its agent's key, or, for a folder job,
// the key that asked for it.
func jobLive(tx *sql.Tx, team, id string) error {
	var kind, own string
	var raw sql.NullString
	err := tx.QueryRow(`SELECT kind, COALESCE(json_extract(spec, '$.agent_key'), ''), links FROM jobs WHERE id = ? AND team = ?`, id, team).Scan(&kind, &own, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTreeRevoked
	}
	if err != nil {
		return fmt.Errorf("queue: read job: %w", err)
	}
	if actsForAgent(kind) {
		if own == "" {
			return ErrTreeRevoked // no key to act with: it never runs
		}
		return live(tx, team, []string{own})
	}
	var l Links
	if raw.Valid && raw.String != "" {
		if err := json.Unmarshal([]byte(raw.String), &l); err != nil {
			return fmt.Errorf("queue: read job links: %w", err)
		}
	}
	return live(tx, team, linkKeys(l))
}
