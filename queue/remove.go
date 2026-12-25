package queue

// Removing a session, or what a removed agent holds on a machine.
//
// The decision is an event in control's record: a session.removed, or the
// key.revoked that ended the agent's key. A removed session's work ends first
// (EndSession): what has not started is withdrawn and what runs is stopped.
// Then control queues one remove job for each machine that may hold something,
// named by that event (Removal), and the machine's runner removes it through
// its one removal function (runner/reclaim.go). Control knows the machines from
// its own rows: where the workspace's copy is, and where turns of the session
// or agent ran.
//
// For a session, the job stands in its workspace's lane as a barrier
// (barrierKinds), as a close does: a turn that is being stopped ends before
// its files go. A machine that is off does its removals when it is back.
//
// The order holds on the runner too. A turn carries the record's place it was
// made at (Spec.RecordSeq), the runner keeps the latest one that ran in each
// home and copy, and a removal whose event is older than that removes
// nothing, so a late or repeated attempt never takes what a turn made since
// uses: another session's in a shared copy, or another turn's of an agent.
//
// Nothing runs in a removed session again: createAt refuses every turn in it
// (ErrSessionRemoved), whoever asks.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/staysup/agentbus/ids"
)

// KindRemove removes a removed session's scratch and home and its workspace's copy, or
// a removed agent's home, from one machine (Spec.Remove). It starts no turn. A
// runner of a build before it refuses it, as any kind it does not run.
const KindRemove = "remove"

// Removal is what a remove job removes, and by which event of the record.
type Removal struct {
	// Event and Seq are the event that decided it, and Why its reason
	// (event.RemovedSession, RemovedAgentRemoved or RemovedKeyRevoked).
	Event string `json:"event"`
	Seq   int64  `json:"seq"`
	Why   string `json:"why"`
	// Session is the removed session, whose scratch and home go, and Workspace the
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
	// Scratch and ScratchBytes: the folder a session with no working folder
	// runs in.
	Scratch      bool  `json:"scratch,omitempty"`
	ScratchBytes int64 `json:"scratch_bytes,omitempty"`
	// HomeGone: the session's own home is not on the machine any more, removed
	// by this attempt or by one before it whose end never came.
	HomeGone bool `json:"home_gone,omitempty"`
}

// Lifecycle is what the queue asks of the record as it makes a turn.
type Lifecycle struct {
	// Removed says whether the session was removed.
	Removed func(session string) (bool, error)
	// At is the record's place now: the seq of its last event.
	At func() int64
}

// LifecycleWith sets how the queue reads removed sessions. Set it before the
// queue is used.
func (q *Queue) LifecycleWith(l Lifecycle) { q.life = &l }

// Lifecycled runs f while no turn is being made. A removal writes its event in
// another store and then ends the session's work here; a turn made between the
// two would be one the removal never saw.
func (q *Queue) Lifecycled(f func() error) error {
	q.lifeMu.Lock()
	defer q.lifeMu.Unlock()
	return f()
}

// ErrSessionRemoved: a turn for a removed session.
var ErrSessionRemoved = errors.New("queue: the session was removed")

// SessionRemoved is why a turn of a removed session is refused.
const SessionRemoved = "this session was removed"

// ReasonSessionRemoved: the turn's session was removed, so the turn was
// withdrawn or stopped.
const ReasonSessionRemoved = "session removed"

// OnSessionRemoved: the session an on delivers to was removed.
const OnSessionRemoved = "session_removed"

// EndSession ends the work of session, which the record says is removed, in
// one write: every turn and message no runner has taken is withdrawn, every
// other turn is asked to stop, as Cancel does, and every on that delivers into
// the session ends. An on elsewhere that watches it stays, so whoever waits for
// one of its turns still hears that it was stopped. Done again it does nothing.
func (q *Queue) EndSession(team, session string) error {
	q.watchMu.Lock()
	defer q.watchMu.Unlock()
	defer q.tell()
	res, _ := json.Marshal(Result{Refused: SessionRemoved, Status: 409})
	err := q.tx(func(tx *sql.Tx) error {
		now := nanos(q.now())
		// A message a working turn has claimed goes too: that turn is being
		// stopped, and its end releases or keeps the note, never the job.
		if _, err := tx.Exec(`UPDATE jobs SET state = ?, cancel = 1, reason = ?, result = ?, updated = ?, ended = ?
			WHERE session = ? AND team = ? AND kind = ? AND state = ?`,
			Cancelled, ReasonSessionRemoved, string(res), now, now, session, team, KindTurn, Queued); err != nil {
			return fmt.Errorf("queue: write job: %w", err)
		}
		// The reason stays on the job until it ends (End, expire).
		if _, err := tx.Exec(`UPDATE jobs SET cancel = 1, reason = ?, updated = ? WHERE session = ? AND team = ? AND kind = ? AND state IN (?, ?)`,
			ReasonSessionRemoved, now, session, team, KindTurn, Taken, Running); err != nil {
			return fmt.Errorf("queue: write job: %w", err)
		}
		if _, err := tx.Exec(`UPDATE ons SET off = ?, off_why = ? WHERE session = ? AND team = ? AND off IS NULL`, now, OnSessionRemoved, session, team); err != nil {
			return fmt.Errorf("queue: remove on: %w", err)
		}
		return nil
	})
	if err == nil {
		q.wake()
	}
	return err
}

// SessionTurn is one turn, or message, of a session's work.
type SessionTurn struct {
	Turn, Session string
	// Message is set for a message offered to a working turn, which is no turn
	// yet (Job.Hidden).
	Message ids.MessageID
	Taken   bool // a runner has it
}

// SessionWork is what EndSession would withdraw and stop now, oldest first.
func (q *Queue) SessionWork(team, session string) ([]SessionTurn, error) {
	rows, err := q.rd.Query(`SELECT COALESCE(turn, ''), state != ?, COALESCE(json_extract(links, '$.message'), ''), `+hidden("j")+` FROM jobs j
		WHERE session = ? AND team = ? AND kind = ? AND ended IS NULL ORDER BY rowid`, Queued, session, team, KindTurn)
	if err != nil {
		return nil, fmt.Errorf("queue: read session work: %w", err)
	}
	defer rows.Close()
	var out []SessionTurn
	for rows.Next() {
		t := SessionTurn{Session: session}
		var message string
		var hides bool
		if err := rows.Scan(&t.Turn, &t.Taken, &message, &hides); err != nil {
			return nil, fmt.Errorf("queue: read session work: %w", err)
		}
		if hides {
			t.Message = ids.MessageID(message)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// StoppedWith are the turns of session its removal stopped, oldest first: those
// a runner had. A turn that had ended by itself before its runner heard is none.
func (q *Queue) StoppedWith(team, session string) ([]string, error) {
	rows, err := q.rd.Query(`SELECT turn FROM jobs j WHERE session = ? AND team = ? AND kind = ? AND reason = ?
		AND EXISTS (SELECT 1 FROM attempts a WHERE a.job = j.id) ORDER BY rowid`, session, team, KindTurn, ReasonSessionRemoved)
	if err != nil {
		return nil, fmt.Errorf("queue: read stopped turns: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("queue: read stopped turns: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// MachinesOf are the machines that may hold files of session: where its turns
// ran, and where the copy of its workspace ws is.
func (q *Queue) MachinesOf(team string, ws ids.WorkspaceID, session string) ([]string, error) {
	out, err := q.ranOn(team, Removal{Session: session})
	if err != nil || len(out) == 0 {
		return out, err // no turn ran: it has made nothing
	}
	m, err := q.machineOfCopy(team, CopyKey(ws, session))
	if err == nil && m != "" && !slices.Contains(out, m) {
		out = append(out, m)
	}
	return out, err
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
		_, made, err := q.create(team, KindRemove, key, spec, Links{}, "", nil)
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
