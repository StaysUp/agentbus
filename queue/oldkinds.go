package queue

import (
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// liveJobKinds are the kinds this build does, or refuses in words of their own
// (an old run_command job).
const liveJobKinds = `('` + KindTurn + `','` + KindFolder + `','` + KindHome + `','` + KindProcesses + `','` + KindRemove + `','` + KindExec + `')`

// endOldKindsTx ends every queued job of a kind this build does not do, failed
// and saying why. Control ends them itself, at its start (RenewLeases): one
// whose time has not come, or whose machine never comes back, waits for no
// runner. None comes later: nothing makes these kinds, and one that runs is
// never queued again (expire).
func endOldKindsTx(tx *sql.Tx, now time.Time) error {
	if _, err := tx.Exec(`UPDATE jobs SET state = ?, reason = ?, updated = ?, ended = ?,
			result = json_object('refused', 'this version of AgentBus does not run jobs of kind "' || kind || '", so it was not done and nothing was changed', 'status', `+strconv.Itoa(http.StatusBadRequest)+`)
		WHERE state = 'queued' AND kind NOT IN `+liveJobKinds, Failed, ReasonSetup, nanos(now), nanos(now)); err != nil {
		return fmt.Errorf("queue: write job: %w", err)
	}
	return nil
}
