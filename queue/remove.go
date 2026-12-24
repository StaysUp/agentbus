package queue

// Removing what an archived session, or a removed agent, holds on a machine.
//
// The decision is an event in control's record: a session.archived with its
// why, or the key.revoked that ended the agent's key. Control queues one
// remove job for each machine that may hold something, named by that event
// (Removal), and the machine's runner removes it through its one removal
// function (runner/reclaim.go). Control knows the machines from its own rows:
// where the workspace's copy is, and where turns of the session or agent ran.
//
// For a session, the job stands in its workspace's lane as a barrier
// (barrierKinds), as a close does. So the turns made before the archive run
// first, and a turn made after it runs once the home and the copy are gone,
// and makes them fresh. That is the order of the record, whatever order the
// machine hears things in: a machine that was off does its removals when it
// is back, before any turn made since.
//
// The order holds on the runner too. A turn carries the record's place it was
// made at (Spec.RecordSeq), the runner keeps the latest one that ran in each
// home and copy, and a removal whose event is older than that removes
// nothing. So a late or repeated attempt never takes the home of a session
// that was brought back and ran again.
//
// A turn asked for in an archived session brings the session back first
// (createAt, Lifecycle.Wake): nothing runs in a session whose archive would
// then take the turn's work with it.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/staysup/agentbus/ids"
)

// KindRemove removes an archived session's home and its workspace's copy, or
// a removed agent's home, from one machine (Spec.Remove). It starts no turn. A
// runner of a build before it refuses it, as any kind it does not run.
const KindRemove = "remove"

// Removal is what a remove job removes, and by which event of the record.
type Removal struct {
	// Event and Seq are the event that decided it, and Why its reason
	// (event.ArchivePerson, ArchiveRetention, RemovedAgentRemoved or
	// RemovedKeyRevoked).
	Event string `json:"event"`
	Seq   int64  `json:"seq"`
	Why   string `json:"why"`
	// Session is the archived session, whose home goes, and Workspace the
	// workspace it ran in, which names the copy's lock. Copy: the copy goes
	// too; with it false, another open session still uses it, or the
	// workspace has none.
	Session   string          `json:"session,omitempty"`
	Workspace ids.WorkspaceID `json:"workspace,omitempty"`
	Copy      bool            `json:"copy,omitempty"`
	// Shared: the copy stays because another session of the workspace is open.
	Shared bool `json:"shared,omitempty"`
	// Agent, in place of Session, is the removed agent, whose home goes.
	Agent ids.AgentID `json:"agent,omitempty"`
}

// RemovedFiles is what a remove job's runner removed (Result.Removed).
type RemovedFiles struct {
	Home      bool   `json:"home,omitempty"`
	HomeBytes int64  `json:"home_bytes,omitempty"`
	Copy      bool   `json:"copy,omitempty"`
	CopyBytes int64  `json:"copy_bytes,omitempty"`
	Kept      string `json:"kept,omitempty"`
	// HomeGone: the session's own home is not on the machine any more, removed
	// by this attempt or by one before it whose end never came.
	HomeGone bool `json:"home_gone,omitempty"`
}

// Lifecycle is what the queue asks of the record as it makes a turn.
type Lifecycle struct {
	// Archived says whether the session is archived.
	Archived func(session string) (bool, error)
	// Wake queues what the session's archive removes, if that is not queued
	// yet, and then brings the session back. It is called with the lifecycle
	// lock held (Lifecycled) and outside any transaction.
	Wake func(session string) error
	// At is the record's place now: the seq of its last event.
	At func() int64
}

// LifecycleWith sets how the queue reads and brings back archived sessions.
// Set it before the queue is used.
func (q *Queue) LifecycleWith(l Lifecycle) { q.life = &l }

// Lifecycled runs f while no turn is being made. An archive decides from what
// is waiting and running and then writes its event, in another store; a turn
// made between the two would be older than an archive that never saw it.
func (q *Queue) Lifecycled(f func() error) error {
	q.lifeMu.Lock()
	defer q.lifeMu.Unlock()
	return f()
}

// errArchived: the turn's session is archived and must be brought back first.
var errArchived = errors.New("queue: the session is archived")

// SessionBusy says whether session has a turn or a command that has not ended.
func (q *Queue) SessionBusy(team, session string) (bool, error) {
	var busy bool
	err := q.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM jobs WHERE team = ? AND ended IS NULL AND kind IN ('turn','exec')
		AND COALESCE(session, json_extract(spec, '$.session')) = ?)`, team, session).Scan(&busy)
	if err != nil {
		return false, fmt.Errorf("queue: read session work: %w", err)
	}
	return busy, nil
}

// removalKey names a removal's job on machine, so one decision queues one job
// there however often it is read. The '/' keeps it apart from every key a
// caller can send (checkIdempotencyKey).
// One key's end may end several agents, so an agent's removal names it.
func removalKey(r Removal, machine string) string {
	key := "remove/" + r.Event + "/" + machine
	if r.Agent != "" {
		key += "/" + string(r.Agent)
	}
	return key
}

// QueueRemoval queues r on every machine that may hold something of it, and
// says how many jobs it made. machine is the one the session's workspace names
// ("" when it names none). A machine that was removed can never be reached: it
// is answered in gone, by its id, for the record to say so.
func (q *Queue) QueueRemoval(team string, r Removal, machine string) (n int, gone []string, err error) {
	copyOn := ""
	if r.Session != "" {
		if copyOn, err = q.machineOfCopy(team, CopyKey(r.Workspace, r.Session)); err != nil {
			return 0, nil, err
		}
	}
	machines, err := q.ranOn(team, r)
	if err != nil {
		return 0, nil, err
	}
	seen := map[string]bool{"": true}
	for _, m := range append([]string{copyOn, machine}, machines...) {
		if seen[m] {
			continue
		}
		seen[m] = true
		key := removalKey(r, m)
		if done, err := q.HasKey(team, key); err != nil {
			return n, gone, err
		} else if done {
			continue
		}
		if live, err := q.machineLive(team, m); err != nil {
			return n, gone, err
		} else if !live {
			gone = append(gone, m)
			continue
		}
		here := r
		spec := Spec{Machine: m}
		if r.Session != "" {
			// The copy is on one machine, and its jobs go only there: the
			// job stands in the workspace's lane only on that one. With no
			// copy recorded yet, that is the machine the workspace names,
			// and with none named, any its turns ran on.
			if m == copyOn || copyOn == "" && (m == machine || machine == "") {
				spec.Workspace = CopyKey(r.Workspace, r.Session)
			} else {
				here.Copy, here.Shared = false, false
			}
		}
		spec.Remove = &here
		_, made, err := q.create(team, KindRemove, key, spec, Links{}, nil, "", nil)
		var removed *RunnerRemovedError
		switch {
		case errors.As(err, &removed):
			gone = append(gone, m)
		case errors.Is(err, ErrSessionClosed):
			// Closed for good by an older build: its copy went then.
		case err != nil:
			return n, gone, err
		case made:
			n++
		}
	}
	return n, gone, nil
}

// QueuedPlace is where session's newest turn that has not ended will run: its
// workspace, its machine, and whether in a copy. The record does not hold the
// workspace yet while its folder is being checked (awaits.go). ok is false when
// the session has no such turn.
func (q *Queue) QueuedPlace(team, session string) (ws ids.WorkspaceID, machine string, isolate, ok bool, err error) {
	var raw string
	err = q.db.QueryRow(`SELECT spec FROM jobs WHERE team = ? AND kind = 'turn' AND ended IS NULL
		AND COALESCE(session, json_extract(spec, '$.session')) = ? ORDER BY rowid DESC LIMIT 1`, team, session).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, false, nil
	}
	if err != nil {
		return "", "", false, false, fmt.Errorf("queue: read session work: %w", err)
	}
	var s Spec
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return "", "", false, false, fmt.Errorf("queue: read session work: %w", err)
	}
	return s.Workspace, s.Machine, s.Isolate, true, nil
}

// machineOfCopy is the machine the copy ws is on, or "".
func (q *Queue) machineOfCopy(team string, ws ids.WorkspaceID) (string, error) {
	var m string
	err := q.db.QueryRow(`SELECT `+copyMachine("s")+` FROM copies s WHERE s.id = ? AND s.team = ?`, string(ws), team).Scan(&m)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("queue: read copy machine: %w", err)
	}
	return m, nil
}

// ranOn are the machines a turn of r's session was taken on, or a turn in the
// own home of r's agent.
func (q *Queue) ranOn(team string, r Removal) ([]string, error) {
	where, arg := `j.session = ?`, r.Session
	if r.Agent != "" {
		where, arg = `json_extract(j.spec, '$.agent_id') = ? AND json_extract(j.spec, '$.agent_home') = '`+HomeAgent+`'`, string(r.Agent)
	}
	rows, err := q.db.Query(`SELECT DISTINCT `+machineColOf("r")+` FROM jobs j JOIN attempts a ON a.job = j.id JOIN runners r ON r.id = a.runner
		WHERE j.team = ? AND j.kind = 'turn' AND `+where+` ORDER BY 1`, team, arg)
	if err != nil {
		return nil, fmt.Errorf("queue: read machines: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, fmt.Errorf("queue: read machines: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// machineLive says whether a sign-in holds machine: seen or not, it may come
// back.
func (q *Queue) machineLive(team, machine string) (bool, error) {
	var live bool
	err := q.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM runners r WHERE r.team = ? AND r.removed IS NULL AND `+roleColOf("r")+` = '' AND `+machineColOf("r")+` = ?)`,
		team, machine).Scan(&live)
	if err != nil {
		return false, fmt.Errorf("queue: read machine: %w", err)
	}
	return live, nil
}

// copyGone is, in SQL, that the ended job of alias a left its workspace with no
// copy: a close or put-away that finished and did not keep it, or a removal
// of the copy that says so (Result.CopyGone), however the rest of it ended.
// Control's own spec says whether a removal takes the copy, so a runner's
// answer closes no workspace it was not asked to.
func copyGone(a string) string {
	return `(` + a + `.kind IN ('close', 'put_away') AND ` + a + `.state = 'finished' AND COALESCE(json_extract(` + a + `.result, '$.kept'), '') = ''
		OR ` + a + `.kind = '` + KindRemove + `' AND json_extract(` + a + `.spec, '$.remove.copy') = 1
			AND json_extract(` + a + `.result, '$.copy_gone') = 1)`
}

// Why a turn ends that a full disk held while the removal of what it would run
// in went first (heldForDisk, endClosedTx): it is older than the decision, so
// it never makes that again.
const (
	ArchivedBeforeStart     = "its session was archived before this turn started; send the turn again to bring the session back"
	AgentRemovedBeforeStart = "its agent was removed before this turn started; send it to another agent"
)

// removeTake is, in SQL, what a remove job j waits for besides its lane:
//
//   - an agent's home: every turn of the agent that has not ended, in any
//     workspace, unless a full disk holds it. A removed agent gets no new
//     ones, and a held one ends with the removal (endClosedTx);
//   - a copy: a turn that makes its own workspace from this copy (Spec.Fork)
//     and has not made it yet, unless a full disk holds that turn, which the
//     removal may free.
//
// And a turn waits while its agent's home is being removed: only one that was
// held can be left then, and it ends with the removal.
var removeTake = `(j.kind = 'turn' AND NOT EXISTS (SELECT 1 FROM jobs rr WHERE rr.team = j.team AND rr.kind = '` + KindRemove + `' AND rr.state IN ('taken','running')
		AND json_extract(rr.spec, '$.remove.agent') = json_extract(j.spec, '$.agent_id'))) OR j.kind NOT IN ('turn', '` + KindRemove + `') OR (j.kind = '` + KindRemove + `' AND
	NOT EXISTS (SELECT 1 FROM jobs ra WHERE ra.team = j.team AND ra.kind = 'turn' AND ra.ended IS NULL
		AND json_extract(ra.spec, '$.agent_id') = json_extract(j.spec, '$.remove.agent') AND NOT ` + heldForDisk("ra") + `)
	AND NOT EXISTS (SELECT 1 FROM jobs rf WHERE rf.team = j.team AND rf.kind = 'turn' AND rf.ended IS NULL
		AND json_extract(j.spec, '$.remove.copy') = 1 AND json_extract(rf.spec, '$.fork.workspace') = ` + jobCopyKey("j") + `
		AND NOT EXISTS (SELECT 1 FROM copies rc WHERE rc.id = ` + jobCopyKey("rf") + ` AND rc.team = rf.team)
		AND NOT ` + heldForDisk("rf") + `))`

// endRemovalsTx ends every queued remove job of a machine that was removed: no
// runner will take it. Its outcome is due, so the record says so.
func endRemovalsTx(tx *sql.Tx, now time.Time) error {
	res, _ := json.Marshal(Result{Refused: MachineRemovedWhy, Status: 409, OutcomeDue: true})
	if _, err := tx.Exec(`UPDATE jobs SET state = ?, reason = ?, result = ?, updated = ?, ended = ?
		WHERE state = 'queued' AND kind = '`+KindRemove+`' AND NOT EXISTS (SELECT 1 FROM runners r WHERE r.team = jobs.team
			AND r.removed IS NULL AND `+roleColOf("r")+` = '' AND `+machineColOf("r")+` = json_extract(jobs.spec, '$.machine'))`,
		Failed, ReasonSetup, string(res), nanos(now), nanos(now)); err != nil {
		return fmt.Errorf("queue: write job: %w", err)
	}
	return nil
}

// MachineRemovedWhy is why nothing could be removed on a machine the person
// took off control.
const MachineRemovedWhy = "the machine was removed from AgentBus, so nothing on it could be removed; what is there stays until somebody removes it by hand"

// archivedSince says whether an archive of session was decided after the
// record's place seq: a turn made then is not continued by a go-on turn, which
// would run after the removal in a session that is archived.
func archivedSince(tx *sql.Tx, team, session string, seq int64) (bool, error) {
	var yes bool
	err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM jobs WHERE team = ? AND kind = '`+KindRemove+`'
		AND json_extract(spec, '$.remove.session') = ? AND json_extract(spec, '$.remove.seq') > ?)`, team, session, seq).Scan(&yes)
	if err != nil {
		return false, fmt.Errorf("queue: read session archive: %w", err)
	}
	return yes, nil
}

// retentionKey is the meta row that holds when the next retention pass is due.
const retentionKey = "retention_next"

// RetentionDue says whether a pass that comes once every is due now by the
// queue's clock, and if so books the next. The first one ever is due after
// every, not at once. The passes are booked with the setting off too, so one
// can come soon after the person turns it on.
func (q *Queue) RetentionDue(every time.Duration) (due bool, err error) {
	err = q.tx(func(tx *sql.Tx) error {
		due = false
		now := q.now()
		var v string
		err := tx.QueryRow(`SELECT value FROM meta WHERE key = ?`, retentionKey).Scan(&v)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("queue: read meta: %w", err)
		}
		if err == nil {
			next, perr := strconv.ParseInt(v, 10, 64)
			if perr == nil && nanos(now) < next {
				return nil
			}
			due = perr == nil
		}
		if _, err := tx.Exec(`INSERT INTO meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
			retentionKey, strconv.FormatInt(nanos(now.Add(every)), 10)); err != nil {
			return fmt.Errorf("queue: write meta: %w", err)
		}
		return nil
	})
	return due && err == nil, err
}
