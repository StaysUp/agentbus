package queue

// Putting a copy away: the close AgentBus asks for itself, so a person never
// has to. The built-in on (recordon.go) queues a put_away job in a sandbox
// workspace's lane whenever its work is applied or discarded, not before the
// quiet time has passed (jobs.not_before). Until then it holds no place in the
// lane: the person's next turn runs at once.
//
// When the job comes due, control decides it inside the take of the runner
// that holds the copy (decidePutAways), from the record and the lane, before
// any job is chosen. The copy goes only when all of these hold:
//
//   - putting copies away is still on in the settings, read as they are now;
//   - no put-away for a later record event of the workspace is waiting (that
//     one decides instead), and no other job of the workspace is waiting or
//     running (a turn, an apply, a discard, an update, a close, a put-away a
//     runner holds);
//   - the record holds nothing that happened in the workspace after the event
//     that queued it (a turn started, an apply, a discard, an update, a close,
//     a preview);
//   - the record's applied state is settled: nothing unapplied
//     (applied.State.Settled). A copy with unapplied work is never touched.
//
// Otherwise the job ends kept, with why, and control writes workspace.kept to
// the record (jobs.CloseLostApplies). When it goes, the take hands it to the
// runner in the same transaction, so nothing can enter the lane between the
// decision and the job; the runner removes the copy as for a close, and control
// records workspace.closed with the put-away's why. Sessions and the record
// stay; the next turn makes a fresh copy, as after Close.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/staysup/agentbus/ids"
)

// ActivityReader says whether the record holds an event of workspace ws after
// seq that is a use of the workspace (a turn started in it, an apply, discard,
// update, close or preview of it).
type ActivityReader func(ws ids.WorkspaceID, after int64) (bool, error)

// ReadActivityWith sets how the queue reads a workspace's activity from the
// record, for a put-away. Set it before the queue is used. Without it no
// put-away goes: each one is kept. Take calls it, and the applied reader,
// inside its own transaction, on the queue's one connection: they read the
// record only and never call back into the queue.
func (q *Queue) ReadActivityWith(r ActivityReader) { q.activity = r }

// RecordSeqReader returns the record's latest committed sequence number.
type RecordSeqReader func() int64

// ReadRecordSeqWith sets how the queue reads the record's latest committed seq
// when a session file upload finishes, so putAwayWhy keeps copies with files
// uploaded at or after the event that queued a put-away.
func (q *Queue) ReadRecordSeqWith(r RecordSeqReader) { q.recordSeq = r }

// PutAwaySetting says whether putting copies away is on in the settings now.
type PutAwaySetting func() bool

// ReadPutAwayWith sets how the queue reads, when a put-away comes due, whether
// putting copies away is still on: the owner may turn it off after a put-away
// was queued, and that brake holds. Without it no put-away goes.
func (q *Queue) ReadPutAwayWith(r PutAwaySetting) { q.putAwayOn = r }

// Why a put-away kept its copy.
const (
	KeptBusy      = "other work of the workspace is waiting or running"
	KeptNewer     = "a put-away for a later event of the workspace will decide instead"
	KeptOff       = "putting copies away is off in the settings"
	KeptUsed      = "the workspace was used after the event that queued this"
	KeptUnapplied = "the workspace holds work that is not applied or discarded"
	KeptNoCopy    = "the workspace has no copy to put away"
	KeptNoRecord  = "the record could not be read, so the copy stays"
)

// putAwaysDue is the FROM and WHERE of the put-aways due now for team ? and
// runner ?: the ones decidePutAways decides, and takeIdle looks for.
func putAwaysDue(now time.Time) string {
	return `FROM jobs j WHERE j.team = ? AND j.kind = 'put_away' AND j.state = 'queued'
		AND j.not_before <= ` + strconv.FormatInt(nanos(now), 10) + `
		AND (NOT EXISTS (SELECT 1 FROM copies s WHERE s.id = ` + jobCopyKey("j") + ` AND s.team = j.team)
			OR EXISTS (SELECT 1 FROM copies s WHERE s.id = ` + jobCopyKey("j") + ` AND s.team = j.team AND ` + copyHeldByID("s") + `))`
}

// decidePutAways decides each put-away that is due and whose copy runner is
// runnerID: one that may not go ends kept, with why, its outcome due for the
// record; one that may go is left queued, for this take to choose. A put-away
// whose workspace has no copy row ends kept too: there is nothing on disk.
func (q *Queue) decidePutAways(tx *sql.Tx, runnerID, team string, now time.Time) error {
	rows, err := tx.Query(`SELECT j.id, j.links, `+jobCopyKey("j")+`, json_extract(j.spec, '$.fork.workspace') IS NOT NULL AND COALESCE(json_extract(j.spec, '$.asked'), 0) = 0,
			COALESCE(json_extract(j.spec, '$.asked'), 0) != 0,
			EXISTS (SELECT 1 FROM copies s WHERE s.id = `+jobCopyKey("j")+` AND s.team = j.team)
		`+putAwaysDue(now)+`
		ORDER BY j.rowid`, team, runnerID)
	if err != nil {
		return fmt.Errorf("queue: read put-aways: %w", err)
	}
	type due struct {
		id, links, ws        string
		fork, asked, hasCopy bool
	}
	var ds []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.links, &d.ws, &d.fork, &d.asked, &d.hasCopy); err != nil {
			rows.Close()
			return fmt.Errorf("queue: read put-aways: %w", err)
		}
		ds = append(ds, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("queue: read put-aways: %w", err)
	}
	for _, d := range ds {
		var l Links
		_ = json.Unmarshal([]byte(d.links), &l)
		why := KeptNoCopy
		if d.hasCopy {
			if why, err = q.putAwayWhy(tx, team, d.id, ids.WorkspaceID(d.ws), d.fork, d.asked, l.Because); err != nil {
				return err
			}
		}
		if why == "" {
			continue // it goes: this take may choose it
		}
		res, _ := json.Marshal(Result{Kept: why, OutcomeDue: true})
		if _, err := tx.Exec(`UPDATE jobs SET state = ?, result = ?, updated = ?, ended = ? WHERE id = ? AND state = 'queued'`,
			Finished, string(res), nanos(now), nanos(now), d.id); err != nil {
			return fmt.Errorf("queue: write job: %w", err)
		}
	}
	return nil
}

// putAwayWhy is why the put-away job id must keep workspace ws's copy, or ""
// when it may go.
//
// Of the workspace's put-aways waiting at once, the one queued for the latest
// record event decides, whatever order they were queued in (one tick can read
// a discard and then an apply, and the apply's on fire first): every older one
// ends kept for it, and it is not held up by them. So a settled copy always
// has one put-away that can still go.
func (q *Queue) putAwayWhy(tx *sql.Tx, team, id string, ws ids.WorkspaceID, fork, asked bool, because *Because) (string, error) {
	if q.putAwayOn == nil || !q.putAwayOn() {
		return KeptOff, nil
	}
	if because == nil {
		return KeptNoRecord, nil
	}
	var newer int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM jobs WHERE team = ? AND `+jobWorkspace+` = ? AND id != ? AND ended IS NULL
		AND kind = 'put_away' AND state = 'queued' AND COALESCE(json_extract(links, '$.because.seq'), 0) > ?`,
		team, string(ws), id, because.Seq).Scan(&newer); err != nil {
		return "", fmt.Errorf("queue: read put-away lane: %w", err)
	}
	if newer > 0 {
		return KeptNewer, nil
	}
	// Other work, and a put-away a runner already holds (a removal under way).
	var busy int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM jobs WHERE team = ? AND `+jobWorkspace+` = ? AND id != ? AND ended IS NULL
		AND (kind IN ('turn','exec','apply','discard','update','close') OR (kind = 'put_away' AND state IN ('taken','running')))`,
		team, string(ws), id).Scan(&busy); err != nil {
		return "", fmt.Errorf("queue: read put-away lane: %w", err)
	}
	if busy > 0 {
		return KeptBusy, nil
	}
	// An in-flight session file upload for this workspace keeps the copy too.
	if err := tx.QueryRow(`SELECT COUNT(*) FROM jobs WHERE team = ? AND state IN ('queued','taken','running') AND kind = 'file'
		AND json_extract(spec, '$.file_workspace') = ?`, team, string(ws)).Scan(&busy); err != nil {
		return "", fmt.Errorf("queue: read put-away lane: %w", err)
	}
	if busy > 0 {
		return KeptBusy, nil
	}
	// A turn of a workspace made from this one's copy, not yet ended, may
	// still need this copy to make its own (forkTake): keep it until it has.
	// A fork whose copy was made and put away since makes it again from its
	// folders once this copy is gone (runner.prepare).
	var forks int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM jobs j WHERE j.team = ? AND j.ended IS NULL
		AND json_extract(j.spec, '$.fork.workspace') = ?
		AND NOT EXISTS (SELECT 1 FROM copies s WHERE s.id = `+jobCopyKey("j")+` AND s.team = j.team)`,
		team, string(ws)).Scan(&forks); err != nil {
		return "", fmt.Errorf("queue: read put-away lane: %w", err)
	}
	if forks > 0 {
		return KeptBusy, nil
	}
	if q.activity == nil || q.applied == nil {
		return KeptNoRecord, nil
	}
	used, err := q.activity(ws, because.Seq)
	if err != nil {
		return KeptNoRecord, nil
	}
	if used {
		return KeptUsed, nil
	}
	// A session file uploaded to this copy at or after because.Seq keeps it.
	var fileSeq int64
	if err := tx.QueryRow(`SELECT COALESCE(file_used_seq, 0) FROM copies WHERE id = ? AND team = ?`, string(ws), team).Scan(&fileSeq); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("queue: read copy file use: %w", err)
	}
	if fileSeq > 0 && fileSeq >= because.Seq {
		return KeptUsed, nil
	}
	st, err := q.applied(ws)
	if err != nil {
		return KeptNoRecord, nil
	}
	if len(st.Unrecorded) > 0 {
		return KeptUnapplied, nil
	}
	if fork {
		// A workspace made from another's copy is never applied: its changes
		// are in the record, so its copy holds nothing it must keep. One made
		// for an asked session is not counted here (decidePutAways): its
		// changes wait for a discard, as any copy's do.
		return "", nil
	}
	// A workspace made for an asked session goes once nothing in it would be
	// applied: each of its turns was applied or changed no file
	// (applied.State.NothingToApply), and a turn that ended with no count keeps it.
	// Any other copy waits for an apply or a discard (Settled).
	if asked && !st.NothingToApply() || !asked && !st.Settled() {
		return KeptUnapplied, nil
	}
	return "", nil
}
