package queue

// A session runs on its machine for its whole life (Take gives a job to a runner
// of its machine, jobMachine), from before its first turn when that names one.
// When the person removes that machine (RemoveRunner retires every sign-in of
// it), the session's work has nowhere to go. So the
// session takes no more turns or reviews, with a plain reason naming the
// machine: a new one is refused (create), and one waiting ends with that
// reason (endRemovedTx), at the removal and in every sweep after it. Work that
// ended stays ended if the machine signs in again; new turns then run. A new
// sign-in that only replaces an older one (adoptMachineTx) leaves the machine
// held, so nothing ends.

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/staysup/agentbus/event"
)

// RunnerRemovedError: a job for a session whose machine was removed.
type RunnerRemovedError struct {
	Machine string // the removed machine's name
	ID      string // and its id
}

func (e *RunnerRemovedError) Error() string { return RunnerRemovedWhy(e.Machine) }

// RunnerRemovedWhy is why a session whose runner was removed takes no more
// work, naming the machine.
func RunnerRemovedWhy(machine string) string {
	return event.Named("the machine "+strconv.Quote(machine), "a machine", func(machine string) string {
		return "this session belongs to " + machine + ", which was removed, so the session takes no more turns; start a new session"
	})
}

// askerRemoved is why a result is not delivered to a session whose machine was removed.
func askerRemoved(machine string) string {
	return "the asking session's machine " + strconv.Quote(machine) + " was removed"
}

// removedNamed are the words of RunnerRemovedWhy and askerRemoved that name the machine.
var removedNamed = regexp.MustCompile(`belongs to the machine "(?:[^"\\]|\\.)*", which was removed|the asking session's machine "(?:[^"\\]|\\.)*" was removed`)

// NamesRemoved says text, a reason as it was kept, names a machine that was removed.
func NamesRemoved(text string) bool {
	return strings.Contains(text, "was removed") && removedNamed.MatchString(text)
}

// UnnamedRemoved is the reason text gives when it names such a machine (NamesRemoved),
// without the name, for a reader who may not know the machine. The reason's own words come
// before the name, so the first match is theirs, whatever the name holds.
func UnnamedRemoved(text string) string {
	if strings.HasPrefix(removedNamed.FindString(text), "the asking session's machine ") {
		return "the asking session's machine was removed"
	}
	return "this session belongs to a machine, which was removed, so the session takes no more turns; start a new session"
}

// folderKind says a job of kind is a folder job (folderKinds).
func folderKind(kind string) bool {
	return kind == KindFolder || kind == KindHome || kind == KindProcesses
}

// endRemovedTx ends every queued job, but folder jobs and removals (which
// endRemovalsTx ends, with their own reason), of a session whose
// runner was removed, with why naming the machine: no other runner takes
// them. It is the one place the rule is applied, at the removal and in
// every sweep (sweepTx), so a job that becomes queued later (a taken
// attempt that expires back to the queue, a first turn's finish that ties
// its session to the runner after the removal) ends too.
func endRemovedTx(tx *sql.Tx, now time.Time) error {
	const waits = `state = 'queued' AND kind NOT IN ` + folderKinds + ` AND kind != '` + KindRemove + `'`
	rows, err := tx.Query(`SELECT team, machine, ` + machineName("g.team", "g.machine") + ` FROM
		(SELECT DISTINCT team, ` + jobMachine("jobs") + ` AS machine FROM jobs WHERE ` + waits + `) g WHERE ` + machineGone("g.team", "g.machine"))
	if err != nil {
		return fmt.Errorf("queue: read jobs: %w", err)
	}
	type gone struct{ team, machine, name string }
	var list []gone
	for rows.Next() {
		var g gone
		if err := rows.Scan(&g.team, &g.machine, &g.name); err != nil {
			rows.Close()
			return fmt.Errorf("queue: read jobs: %w", err)
		}
		list = append(list, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, g := range list {
		res, _ := json.Marshal(Result{Refused: RunnerRemovedWhy(g.name), Status: 409}) // 409 Conflict, as the API answers it
		if _, err := tx.Exec(`UPDATE jobs SET state = ?, reason = ?, result = ?, updated = ?, ended = ?
			WHERE `+waits+` AND team = ? AND `+jobMachine("jobs")+` = ?`,
			Failed, ReasonSetup, string(res), nanos(now), nanos(now), g.team, g.machine); err != nil {
			return fmt.Errorf("queue: write job: %w", err)
		}
	}
	return nil
}
