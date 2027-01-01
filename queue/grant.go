package queue

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/staysup/agentbus/ids"
)

// errNoOwner: Open was given no owner. A queue makes jobs from the moment it
// opens, so it never opens without one (found in review 2026-12-08,
// t_f712813f68f84d63: a queue opened without its owner made jobs that
// named none).
var errNoOwner = errors.New("queue: the owner is empty")

// giveOwner gives the jobs made before 0.6.15, which name no owner, the
// queue's owner (Open): a job's owner is then always on its row, and nothing
// reads an empty one as anybody.
func giveOwner(db *sql.DB, owner ids.OwnerID) error {
	if _, err := db.Exec(`UPDATE jobs SET owner = ? WHERE owner = ''`, string(owner)); err != nil {
		return fmt.Errorf("queue: give older jobs their owner: %w", err)
	}
	return nil
}
