package queue

// Whether a key, a sign-in code or a job is live: the one answer, here
// (his rule, 2026-12-10, replacing checks at the moment a thing was made,
// which failed review twice).
//
// A key, a code or a job is live only while every link of its maker chain
// is live, checked when it is used. A key's link up is the key or turn that
// made it (made_by). A turn's links up are the key it was asked with
// (links.key_id), the turn that asked for it (links.chain.by), the turn whose
// result it delivers (links.result_of.turn), the turn it continues
// (links.retry.of) and the on's maker that delivered it (links.made_by). The
// chain ends at the person: a key no key or turn made, or a turn asked with
// no key.
//
// Only a revoked key ends a chain. A turn that ended, finished or stopped,
// ends nothing: a stop is an action on running work, and what that work
// asked for, or made, keeps going (his call, 2026-12-10). Revoking a key
// marks that one key; everything below it is refused at its next use,
// because its chain reaches the revoked key. The tree revoke
// (RevokeKeyTree) still stops the running turns below it, as an action.
//
// Prior art: a macaroon, a Biscuit token and a UCAN hold only while every
// link of their delegation chain holds, checked at use.
//
// Cost: one indexed point read per link (api_keys by its primary key, jobs
// by the unique jobs_turn index), each link read once (seen). A key ten
// links deep is ten reads (BenchmarkLiveTenLinks). Turn jobs are never
// deleted (dropJobs removes previews only), so a chain can always be walked
// to its top.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ErrTreeRevoked: the key, code or work traces back to a revoked key.
var ErrTreeRevoked = errors.New("queue: the key this work traces back to is revoked")

// rowReader is a *sql.DB or a *sql.Tx.
type rowReader interface {
	QueryRow(query string, args ...any) *sql.Row
}

// Live says ErrTreeRevoked when ref, a key id (key_...) or a turn id, is
// below a revoked key, and nil when every link of its chain is live. It
// reads through the readers (readsOffTheWriter): a revoke is seen once it
// commits, and the check never waits in the writer's line.
func (q *Queue) Live(team, ref string) error { return live(q.rd, team, []string{ref}) }

// WithLive runs fn while holding the queue's write transaction, only if ref
// (a key id or a turn id; empty always passes) is live. Because the queue's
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

// live walks up from refs, keys and turns, and says ErrTreeRevoked at the
// first revoked key. A key no row holds is no link: ErrTreeRevoked too. A
// turn no job holds has nothing above it that the queue knows.
func live(db rowReader, team string, refs []string) error {
	seen := map[string]bool{}
	todo := append([]string(nil), refs...)
	for len(todo) > 0 {
		ref := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if ref == "" || seen[ref] {
			continue
		}
		seen[ref] = true
		if strings.HasPrefix(ref, "key_") {
			var revoked bool
			var madeBy sql.NullString
			err := db.QueryRow(`SELECT revoked IS NOT NULL, made_by FROM api_keys WHERE team = ? AND id = ?`, team, ref).Scan(&revoked, &madeBy)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				return ErrTreeRevoked
			case err != nil:
				return fmt.Errorf("queue: read key: %w", err)
			case revoked:
				return ErrTreeRevoked
			}
			todo = append(todo, madeBy.String)
			continue
		}
		var raw sql.NullString
		err := db.QueryRow(`SELECT links FROM jobs WHERE team = ? AND turn = ?`, team, ref).Scan(&raw)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			continue
		case err != nil:
			return fmt.Errorf("queue: read job: %w", err)
		}
		var l Links
		if raw.Valid && raw.String != "" {
			if err := json.Unmarshal([]byte(raw.String), &l); err != nil {
				return fmt.Errorf("queue: read job links: %w", err)
			}
		}
		todo = append(todo, linkParents(l)...)
	}
	return nil
}

// linkParents are the links up from work with links l: the one list both
// live (up) and keyTree (down, by the same fields) read.
func linkParents(l Links) []string {
	up := []string{l.KeyID, l.MadeBy}
	if l.Chain != nil {
		up = append(up, l.Chain.By)
	}
	if l.ResultOf != nil {
		up = append(up, l.ResultOf.Turn)
	}
	if l.Retry != nil {
		up = append(up, l.Retry.Of)
	}
	if l.ApplyBy != nil {
		up = append(up, l.ApplyBy.KeyID, l.ApplyBy.Turn)
	}
	return up
}
