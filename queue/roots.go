package queue

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// BlobRoots are the blobs the queue still names, from which every blob a
// session may still need is reached: the store keeps those and may remove
// the rest (jobs.Sweep).
type BlobRoots struct {
	// Trees are content trees: each snapshot's top tree and its .git tree.
	Trees []string
	// Changesets are changeset blobs (workspace.Changeset): each turn's,
	// the two an apply goes between, and the two of each update.
	Changesets []string
	// Blobs are named alone: each snapshot's blob of its files' times.
	Blobs []string
}

// BlobRoots reads the roots of every job but those of a closed session. A
// snapshot job belongs to the session of the turn whose attempt asked for
// it; a job of no session yet is kept.
func (q *Queue) BlobRoots() (BlobRoots, error) {
	var out BlobRoots
	rows, err := q.db.Query(`SELECT j.spec, j.result FROM jobs j
		WHERE NOT EXISTS (SELECT 1 FROM copies s WHERE s.closed IS NOT NULL AND s.id = COALESCE(NULLIF(json_extract(j.spec, '$.workspace'), ''), j.session,
			(SELECT COALESCE(NULLIF(json_extract(t.spec, '$.workspace'), ''), t.session) FROM attempts a JOIN jobs t ON t.id = a.job
				WHERE j.kind = 'snapshot' AND a.id = substr(j.idem_key, length('snapshot/') + 1))))`)
	if err != nil {
		return out, fmt.Errorf("queue: read blob roots: %w", err)
	}
	if err := out.addJobs(rows); err != nil {
		return out, err
	}
	// A session's own snapshot id, for a session made from one.
	srows, err := q.db.Query(`SELECT snapshot FROM copies WHERE closed IS NULL AND snapshot <> ''`)
	if err != nil {
		return out, fmt.Errorf("queue: read blob roots: %w", err)
	}
	return out, out.addSnapshots(srows)
}

// RunnerBlobRoots are the roots of the blobs a runner may read: those of
// every job of each session it holds an attempt of that has not ended or
// ended within recent, the snapshot jobs of those sessions' attempts
// included; of each job it holds so with no session; and each such
// session's own snapshot. Its apply and snapshot jobs, of its machine's
// folders, are its jobs too.
func (q *Queue) RunnerBlobRoots(runnerID string, recent time.Duration) (BlobRoots, error) {
	var out BlobRoots
	since := nanos(q.now().Add(-recent))
	// copy is the workspace a job's blobs belong to (its spec workspace, or its
	// session, its own workspace), so the roots keep every blob of the one copy
	// a workspace shares -- the snapshots and jobs of an asked session included,
	// not only the held session's. A snapshot job has no spec workspace; its
	// copy is its attempt's turn's.
	const held = `WITH held AS (SELECT j.id,
			COALESCE(NULLIF(json_extract(j.spec, '$.workspace'), ''), j.session,
				(SELECT COALESCE(NULLIF(json_extract(t.spec, '$.workspace'), ''), t.session) FROM attempts sa JOIN jobs t ON t.id = sa.job
					WHERE j.kind = 'snapshot' AND sa.id = substr(j.idem_key, length('snapshot/') + 1))) AS copy
		FROM attempts r JOIN jobs j ON j.id = r.job WHERE r.runner = ? AND (r.ended IS NULL OR r.ended >= ?)),
	cc AS (SELECT DISTINCT copy FROM held WHERE copy IS NOT NULL) `
	rows, err := q.db.Query(held+`
		SELECT spec, result FROM jobs WHERE id IN (SELECT id FROM held)
		UNION ALL
		SELECT spec, result FROM jobs WHERE `+jobWorkspace+` IN (SELECT copy FROM cc)
		UNION ALL
		SELECT s.spec, s.result FROM jobs t JOIN attempts a ON a.job = t.id
			JOIN jobs s ON s.team = t.team AND s.idem_key = 'snapshot/' || a.id AND s.kind = 'snapshot'
			WHERE COALESCE(NULLIF(json_extract(t.spec, '$.workspace'), ''), t.session) IN (SELECT copy FROM cc)`, runnerID, since)
	if err != nil {
		return out, fmt.Errorf("queue: read blob roots: %w", err)
	}
	if err := out.addJobs(rows); err != nil {
		return out, err
	}
	srows, err := q.db.Query(held+`SELECT snapshot FROM copies WHERE id IN (SELECT copy FROM cc) AND snapshot <> ''`, runnerID, since)
	if err != nil {
		return out, fmt.Errorf("queue: read blob roots: %w", err)
	}
	return out, out.addSnapshots(srows)
}

// addJobs adds the roots of each job's spec and result that rows reads.
func (out *BlobRoots) addJobs(rows *sql.Rows) error {
	defer rows.Close()
	for rows.Next() {
		var spec string
		var result *string
		if err := rows.Scan(&spec, &result); err != nil {
			return fmt.Errorf("queue: read blob roots: %w", err)
		}
		var sp Spec
		if json.Unmarshal([]byte(spec), &sp) == nil {
			out.Changesets = appendSet(out.Changesets, sp.ApplyFrom, sp.ApplyTo)
		}
		if result == nil {
			continue
		}
		res, _ := ReadResult(json.RawMessage(*result))
		out.Changesets = appendSet(out.Changesets, res.Changeset)
		if u := res.Update; u != nil {
			// An update's folder baseline (from) and merge (to) changesets are
			// named by a later apply, which may come after the retention grace
			// period, so they are roots until then -- or the sweep removes them
			// and the apply fails.
			out.Changesets = appendSet(out.Changesets, u.From, u.To)
		}
		// A turn's own updates, the same: the latest one sets the next
		// apply's baseline until an apply or a discard (#248).
		for _, u := range res.Updates {
			out.Changesets = appendSet(out.Changesets, u.From, u.To)
		}
		if s := res.Snapshot; s != nil {
			out.Trees = appendSet(out.Trees, s.ID, s.Git)
			out.Blobs = appendSet(out.Blobs, s.Times)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("queue: read blob roots: %w", err)
	}
	return nil
}

// addSnapshots adds each session snapshot id rows reads as a tree.
func (out *BlobRoots) addSnapshots(rows *sql.Rows) error {
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return fmt.Errorf("queue: read blob roots: %w", err)
		}
		out.Trees = appendSet(out.Trees, id)
	}
	return rows.Err()
}

func appendSet(to []string, hs ...string) []string {
	for _, h := range hs {
		if h != "" {
			to = append(to, h)
		}
	}
	return to
}

// Current says the attempt is the runner's and current: ErrNotFound,
// ErrStale and the like otherwise, as the other attempt calls answer. It
// answers the attempt's job.
func (q *Queue) Current(runnerID, attemptID string, number int) (Job, error) {
	j, _, err := q.CurrentAttempt(runnerID, attemptID, number)
	return j, err
}

// Ran is the job and the attempt runnerID ran as attemptID with number,
// current or ended: what the attempt's record belongs to. A runner sends
// its attempt's record from its own store, an outbox, until control has it
// all (runner/outbox.go), and a call can end after its attempt did, so the
// record outlives the attempt's lease. Only the runner that ran it.
func (q *Queue) Ran(runnerID, attemptID string, number int) (Job, Attempt, error) {
	var j Job
	var a Attempt
	err := q.tx(func(tx *sql.Tx) error {
		var err error
		a, err = scanAttempt(tx.QueryRow(`SELECT `+attemptCols+` FROM attempts WHERE id = ? AND runner = ?`, attemptID, runnerID))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err == nil && a.Number != number {
			return ErrStale
		}
		if err != nil {
			return fmt.Errorf("queue: read attempt: %w", err)
		}
		if j, err = scanJob(tx.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE id = ?`, a.Job)); err != nil {
			return fmt.Errorf("queue: read job: %w", err)
		}
		return nil
	})
	return j, a, err
}

// CurrentAttempt is Current with the attempt itself.
//
// It reads through the readers (rd, as Open says why) and goes to the
// writer only when there is something to write: an attempt whose lease has
// run out by the clock, which current settles (expire) in a transaction.
// Every request with a turn token asks this at the door (jobs.attemptJob);
// on the writer each one waited in one line with every write (2026-12-21,
// the step after 3159c9b; TestTurnRouteDoesNotWaitForAWrite). A read sees
// the last commit, and a lease it finds alive the transaction would too:
// extendIfAway only lengthens leases. A lease that looks run out goes to the
// transaction, which extends it first if control was away.
func (q *Queue) CurrentAttempt(runnerID, attemptID string, number int) (Job, Attempt, error) {
	j, a, settled, err := q.currentRead(runnerID, attemptID, number)
	if settled {
		return j, a, err
	}
	err = q.tx(func(tx *sql.Tx) error {
		var err error
		a, j, err = current(tx, q.txNow(), runnerID, attemptID, number)
		return err
	})
	return j, a, err
}

// currentRead is current through the readers, in one read transaction so
// the attempt and its job are of one commit. settled says it has the answer;
// false leaves the attempt to the writer: its lease ran out by the clock and
// no accepted finish holds it, so current must settle it.
func (q *Queue) currentRead(runnerID, attemptID string, number int) (j Job, a Attempt, settled bool, err error) {
	tx, err := q.rd.Begin()
	if err != nil {
		return j, a, true, fmt.Errorf("queue: begin read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	a, err = scanAttempt(tx.QueryRow(`SELECT `+attemptCols+` FROM attempts WHERE id = ? AND runner = ?`, attemptID, runnerID))
	if errors.Is(err, sql.ErrNoRows) {
		return j, a, true, ErrNotFound
	}
	if err != nil {
		return j, a, true, fmt.Errorf("queue: read attempt: %w", err)
	}
	if j, err = scanJob(tx.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE id = ?`, a.Job)); err != nil {
		return j, a, true, fmt.Errorf("queue: read job: %w", err)
	}
	if a.Number != number || j.Attempt != a.ID || (a.State != Taken && a.State != Running) {
		return j, a, true, ErrStale
	}
	if q.now().Before(a.LeaseUntil) || accepted(tx, a.ID) {
		return j, a, true, nil
	}
	return j, a, false, nil
}

// KeepTurnUpdates puts updates, each one's From and To, on ended turn job
// id's kept result, when that names none yet. kept says whether it did.
func (q *Queue) KeepTurnUpdates(team, id string, updates []UpdateResult) (kept bool, err error) {
	if len(updates) == 0 {
		return false, nil
	}
	err = q.tx(func(tx *sql.Tx) error {
		var raw sql.NullString
		if err := tx.QueryRow(`SELECT result FROM jobs WHERE team = ? AND id = ? AND kind = 'turn' AND ended IS NOT NULL`,
			team, id).Scan(&raw); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return fmt.Errorf("queue: keep turn updates: %w", err)
		}
		res, err := ReadResult(json.RawMessage(raw.String))
		if err != nil || len(res.Updates) > 0 {
			return nil
		}
		for _, u := range updates {
			res.Updates = append(res.Updates, UpdateResult{From: u.From, To: u.To})
		}
		b, err := json.Marshal(res)
		if err != nil {
			return fmt.Errorf("queue: keep turn updates: %w", err)
		}
		if _, err := tx.Exec(`UPDATE jobs SET result = ? WHERE team = ? AND id = ?`, string(b), team, id); err != nil {
			return fmt.Errorf("queue: keep turn updates: %w", err)
		}
		kept = true
		return nil
	})
	return kept, err
}
