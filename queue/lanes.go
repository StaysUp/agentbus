package queue

import (
	"database/sql"
	"errors"
)

// Lanes: which place a job takes on its runner. A runner takes each lane on
// its own, and control counts each lane apart (Take):
//
//   - folders: a folder job of the runner's machine (folderKinds), in one of
//     its FolderCapacity places, so an apply never waits behind turns;
//   - delegated: a turn an agent started, or a reply delivered into a session
//     an agent started (delegatedJob). At most the machine's turns at once run
//     on its runner (atonce.go, read at every take, so a change holds with no
//     restart); the rest wait, oldest first;
//   - interactive: everything else that is not a folder job: the turns the
//     person sends, replies delivered into the person's own sessions, and the
//     lane jobs (discard, update, close, put-away). Not counted: they start at
//     once, whatever delegated work runs (his call, 2026-11-26).
//
// As CI systems keep work apart: Buildkite routes jobs to queues that agent
// pools serve, and caps a job group with concurrency groups; GitHub Actions
// routes by runner labels and serialises with concurrency groups; Temporal
// polls a task queue per kind of work, each worker bounding its own slots.
// Here the runner is one per machine, so the lanes are its places and control,
// which holds the record, counts them.
//
// A workspace's jobs still run one at a time on its one copy (laneTake): the
// person's message waits for a turn that runs there and for its own session's
// earlier turns, but goes ahead of delegated turns that have not started
// (laneOrder), since those hold no copy yet.

import "fmt"

// Lane is which of a runner's places a take is for.
type Lane string

const (
	LaneFolders     Lane = "folders"
	LaneDelegated   Lane = "delegated"
	LaneInteractive Lane = "interactive"
)

// Known says l is one of the lanes.
func (l Lane) Known() bool {
	return l == LaneFolders || l == LaneDelegated || l == LaneInteractive
}

// delegatedJob is the one rule of a delegated job, in SQL, for a job of alias
// a. It is decided by who asked, never by where the work belongs:
//
//   - a turn an agent asked for, with its turn token, is delegated wherever it
//     lands, its own root session too: its links name the asking turn
//     (Chain.By, set from the token on every such turn, api/tokens.go);
//   - a reply an on delivers (ResultOf) is delegated unless it lands in a
//     session whose own turns are the person's: one that roots its own tree,
//     as every session the person started does (treeOf), and no session an
//     agent started does. The receiving session decides, not the reply's tree,
//     which is that of the session it came from;
//   - every other turn is the person's: an API key's, the cockpit's.
//
// (Codex reviews: evt_ffeb7b5ccdb2ee05, read from the tree alone a turn an
// agent asked for in its own root session counted as the person's; round 3, a
// reply from one of the person's sessions into another counted as delegated.)
// Every reader uses it: Take, the lane order, TurnsAhead, the waiting counts,
// GET /api/v0/runners and Queue.JobDelegated. There is no second copy.
func delegatedJob(a string) string {
	return `(` + delegatedOwn(a) + ` OR (` + a + `.kind = 'turn' AND json_extract(` + a + `.links, '$.retry') IS NOT NULL
		AND EXISTS (SELECT 1 FROM jobs rf WHERE rf.team = ` + a + `.team AND rf.turn = json_extract(` + a + `.links, '$.retry.first')
			AND ` + delegatedOwn("rf") + `)))`
}

// delegatedOwn is delegatedJob without its one inherited case: a turn that
// continues another whose vendor could not be reached (retry.go) is
// delegated when the first turn of its tries was, so a retry of a delivered
// result keeps that result's lane.
func delegatedOwn(a string) string {
	return `(` + a + `.kind = 'turn' AND (COALESCE(json_extract(` + a + `.links, '$.chain.by'), '') != ''
		OR (json_extract(` + a + `.links, '$.result_of') IS NOT NULL AND NOT EXISTS (SELECT 1 FROM jobs rs
			WHERE rs.team = ` + a + `.team AND rs.session = ` + a + `.session AND rs.kind = 'turn' AND rs.tree = rs.session))))`
}

// JobDelegated says the job is delegated work, as delegatedJob decides it.
func (q *Queue) JobDelegated(team, id string) (bool, error) {
	var d bool
	err := q.db.QueryRow(`SELECT `+delegatedJob("j")+` FROM jobs j WHERE j.team = ? AND j.id = ?`, team, id).Scan(&d)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	return d, err
}

// laneFilter is Take's filter of the jobs of lane l, and how many places the
// runner has in it: the folder jobs its report says it runs at once
// (folderPlaces), its machine's turns at once for delegated turns (atOnce,
// atonce.go), or -1 for no count.
func laneFilter(l Lane, atOnce int, caps *Capabilities) (kinds string, places int) {
	switch l {
	case LaneFolders:
		return `j.kind IN ` + folderKinds, caps.folderPlaces()
	case LaneDelegated:
		return `j.kind NOT IN ` + folderKinds + ` AND ` + delegatedJob("j"), atOnce
	default:
		return `j.kind NOT IN ` + folderKinds + ` AND NOT ` + delegatedJob("j"), -1
	}
}

// DelegatedCount is how the delegated lane stands now, for a screen: the
// delegated turns each runner has taken or runs, and those waiting for a
// place. Each machine's limit is its own (Runner.Capacity).
type DelegatedCount struct {
	Busy map[string]int // by runner id
	// Waiting: delegated turns queued and due whose workspace's lane is free,
	// so a place is all they wait for. A turn waiting for an earlier job of
	// its own workspace is not counted.
	Waiting int
	// WaitingFor: the same turns, by the runner that will take each one: the
	// runner holding its workspace's copy, or else the runner of the machine
	// it names, the one seen last. A turn bound to neither (a first turn that
	// names no machine) may go to any runner, so it counts in Waiting only.
	WaitingFor map[string]int
}

// Delegated reads the delegated lane of team.
func (q *Queue) Delegated(team string) (DelegatedCount, error) {
	c := DelegatedCount{Busy: map[string]int{}, WaitingFor: map[string]int{}}
	rows, err := q.db.Query(`SELECT a.runner, COUNT(*) FROM attempts a JOIN jobs j ON j.id = a.job
		WHERE j.team = ? AND a.state IN ('taken','running') AND `+delegatedJob("j")+` GROUP BY a.runner`, team)
	if err != nil {
		return c, fmt.Errorf("queue: count attempts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return c, fmt.Errorf("queue: count attempts: %w", err)
		}
		c.Busy[id] = n
	}
	if err := rows.Err(); err != nil {
		return c, fmt.Errorf("queue: count attempts: %w", err)
	}
	now := nanos(q.now())
	machine := `COALESCE(json_extract(%s, '$.machine'), '')`
	wait, err := q.db.Query(`SELECT COALESCE(
			(SELECT (SELECT r.id FROM runners r WHERE r.team = s.team AND r.removed IS NULL AND `+copyHeldBy("s", "r")+` ORDER BY r.seen DESC, r.id LIMIT 1)
				FROM copies s WHERE s.id = `+jobCopyKey("j")+` AND s.team = j.team),
			(SELECT r.id FROM runners r WHERE r.team = j.team AND r.removed IS NULL AND `+fmt.Sprintf(machine, "j.spec")+` != ''
				AND `+fmt.Sprintf(machine, "r.caps")+` = `+fmt.Sprintf(machine, "j.spec")+` ORDER BY r.seen DESC LIMIT 1), '')
		FROM jobs j WHERE j.team = ? AND j.state = 'queued' AND `+delegatedJob("j")+` AND `+due("j", now)+`
		AND NOT EXISTS (SELECT 1 FROM jobs o WHERE o.team = j.team AND o.id != j.id AND (`+laneTake(now)+`))`, team)
	if err != nil {
		return c, fmt.Errorf("queue: count jobs: %w", err)
	}
	defer wait.Close()
	for wait.Next() {
		var id string
		if err := wait.Scan(&id); err != nil {
			return c, fmt.Errorf("queue: count jobs: %w", err)
		}
		c.Waiting++
		if id != "" {
			c.WaitingFor[id]++
		}
	}
	if err := wait.Err(); err != nil {
		return c, fmt.Errorf("queue: count jobs: %w", err)
	}
	return c, nil
}
