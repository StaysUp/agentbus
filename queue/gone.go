package queue

// A runner that stopped asking for work, and came back. Whether a runner is
// answering is a fact of its row (seen), so control finds it in its own store,
// not in a memory of the last look that a restart loses: MarkGone stamps each
// row that has not asked for RunnerFresh with when control found it so
// (runners.gone), and the first write of seen after that clears it
// (runners_back, due.go). Each of the two marks a due fact in the same
// statement (runner.gone, runner.back), and no heartbeat or report marks
// anything more, however often the runner asks.
//
// What is promised: with a due pass between them, which normally runs at
// once, every absence and every return is told once, in order. A row holds
// one mark of each kind, so an absence and a return that come true again
// before a pass merge with the ones before, and the latest are told: the
// record never holds a runner.back with no runner.gone before it, nor two of
// one kind in a row for a machine, and its last word is the machine's state.
// The promise is the machine's, which the events name: a row that takes over
// its machine takes over its absence too (takeOverTx). A runner quiet when
// the marks came is found gone once, like any other.

import (
	"database/sql"
	"fmt"
)

// MarkGone stamps each live row of a named machine that has not asked for
// work within RunnerFresh, and is not already stamped, as gone now, and
// answers those rows. Not before this queue has been open RunnerFresh: a
// runner could not reach a control that was stopped, which is no absence of
// the runner's.
//
// A machine that joined and never ran (seen is 0) did not go anywhere, so it is
// not marked: its row says so (Runner.Never).
//
// Only a runner's row: one from before 0.5 with a role (a connector) can name
// the same machine as its runner's and never asks again, so its silence says
// nothing of the machine.
func (q *Queue) MarkGone() ([]Runner, error) {
	now := q.now()
	if now.Sub(q.opened) < RunnerFresh {
		return nil, nil
	}
	var out []Runner
	where := ` WHERE removed IS NULL AND gone IS NULL AND seen > 0 AND seen < ? AND ` + roleCol + ` = '' AND ` + machineCol + ` != ''`
	err := q.tx(func(tx *sql.Tx) error {
		out = nil
		rows, err := tx.Query(`SELECT `+runnerCols+` FROM runners`+where, nanos(now.Add(-RunnerFresh)))
		if err != nil {
			return fmt.Errorf("queue: read runners: %w", err)
		}
		for rows.Next() {
			r, err := scanRunner(rows)
			if err != nil {
				rows.Close()
				return fmt.Errorf("queue: read runners: %w", err)
			}
			out = append(out, r)
		}
		if err := closeRows(rows); err != nil {
			return fmt.Errorf("queue: read runners: %w", err)
		}
		if len(out) == 0 {
			return nil
		}
		if _, err := tx.Exec(`UPDATE runners SET gone = ?`+where, nanos(now), nanos(now.Add(-RunnerFresh))); err != nil {
			return fmt.Errorf("queue: mark runners gone: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(out) > 0 {
		q.tell()
	}
	return out, nil
}
