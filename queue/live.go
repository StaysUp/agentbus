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
// Prior art: a macaroon, a Biscuit token and a UCAN hold only while every
// link of their delegation chain holds, checked at use.
//
// Cost: one point read by primary key per key up the chain, each read once.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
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
		for strings.HasPrefix(ref, "key_") && !seen[ref] {
			seen[ref] = true
			var revoked bool
			var name string
			var madeBy sql.NullString
			err := db.QueryRow(`SELECT revoked IS NOT NULL, name, made_by FROM api_keys WHERE team = ? AND id = ?`, team, ref).Scan(&revoked, &name, &madeBy)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				return &KeyEnded{ID: ref}
			case err != nil:
				return fmt.Errorf("queue: read key: %w", err)
			case revoked:
				return &KeyEnded{ID: ref, Name: name}
			}
			ref = madeBy.String
		}
	}
	return nil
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
	if turn == "" || strings.HasPrefix(turn, "key_") {
		return "", nil
	}
	return keyOfTurn(db, team, turn)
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
