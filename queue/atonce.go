package queue

// Turns at once: how many delegated turns (turns agents started) one machine
// runs at once. It has one owner, the machine's row on control (his call,
// 2026-12-03; plans/PLAN_0_6_11_settings.md section 9). The row holds a
// value only when someone set one: the person, through the API
// (SetTurnsAtOnce), or the upgrade, which carried a value set before 0.6.11
// (CarryTurnsAtOnce). Otherwise the machine's default holds, which its
// runner works out and reports (inventory.turns; DESIGN_0_6_11 3.0: the
// runner manages its machine), so nobody has to set anything. Control works
// out no default of its own: a machine that reported none runs no delegated
// turn until it does.
//
// A take reads the row in its own transaction, so a change holds for the
// next take, with no restart. A runner's beat or enroll never writes it. Turns
// at once only makes delegated turns wait; it never refuses one.
//
// Prior art: OpenStack Placement keeps a provider's capacity on the
// provider's own inventory record, and an operator's adjustment (reserved,
// allocation_ratio) on that same record; Kubernetes keeps max-pods per node.
// Neither has a global number, and neither has one here.

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
)

const (
	// MaxTurnsAtOnce bounds a value set on a machine.
	MaxTurnsAtOnce = 64
	// oldDelegatedAtOnce is the default of the retired setting
	// limits.max_delegated_at_once, which the upgrade reads where it was not
	// set.
	oldDelegatedAtOnce = 8
	// oldNoCapacity is what a runner before 0.6.11 reported with no
	// -capacity: "the settings decide".
	oldNoCapacity = 64
)

// turnsAtOnce is a machine's turns at once: its row's value when one is set,
// else the default its runner reported, else 0.
func turnsAtOnce(set sql.NullInt64, caps *Capabilities) int {
	if set.Valid && set.Int64 >= 1 {
		return int(set.Int64)
	}
	if caps == nil || caps.Inventory == nil {
		return 0
	}
	return caps.Inventory.Turns.Total
}

// folderPlaces is how many folder jobs the runner's report says it runs at
// once (inventory.folder_jobs), or FolderCapacity for a report with none,
// such as a runner's enroll before its first report: control keeps no count
// of its own for a runner that reported one.
func (c *Capabilities) folderPlaces() int {
	if c == nil || c.Inventory == nil || c.Inventory.FolderJobs.Total < 1 {
		return FolderCapacity
	}
	return c.Inventory.FolderJobs.Total
}

// SetTurnsAtOnce sets machine's turns at once (its id, con_ and 16 hex
// digits) to n, 1 to MaxTurnsAtOnce, or with nil returns it to the machine's
// default. The value goes on the row that stands for the machine (Machine),
// and stays with the machine when it signs in again (adoptMachineTx). It
// answers ErrNotFound for no such machine of team (any other shape of id, a
// runner row's own id among them), ErrBadState for a value out of range.
func (q *Queue) SetTurnsAtOnce(team, machine string, n *int) (Runner, error) {
	return q.SetTurnsAtOnceBy(team, machine, n, "")
}

// SetTurnsAtOnceBy is SetTurnsAtOnce asked by by, a key id (key_...) or turn
// id: checked in the same transaction as the update, so a caller whose chain
// was revoked first gets ErrTreeRevoked and writes nothing.
func (q *Queue) SetTurnsAtOnceBy(team, machine string, n *int, by string) (Runner, error) {
	if n != nil && (*n < 1 || *n > MaxTurnsAtOnce) {
		return Runner{}, ErrBadState
	}
	var v any
	if n != nil {
		v = *n
	}
	if err := q.tx(func(tx *sql.Tx) error {
		if err := live(tx, team, []string{by}); err != nil {
			return err
		}
		id, err := machineRowTx(tx, team, machine)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE runners SET at_once = ? WHERE id = ?`, v, id); err != nil {
			return fmt.Errorf("queue: write runner: %w", err)
		}
		return nil
	}); err != nil {
		return Runner{}, err
	}
	q.wake() // a raised value may let a waiting turn start
	return q.Machine(team, machine)
}

// carriedKey marks, in the queue's meta table, that CarryTurnsAtOnce ran.
const carriedKey = "turns_at_once_carried"

// CarryTurnsAtOnce is the one upgrade step of turns at once, run at control's
// start before any take. It runs once per queue: each machine enrolled
// before 0.6.11 takes the number it ran then, the smaller of the retired
// setting and the capacity its runner reported, where either was set; a
// machine with neither keeps its default. setting is the stored
// limits.max_delegated_at_once, and set false when the person never set it.
// It answers how many machines got a value; 0, and nothing written, on any
// later call.
func (q *Queue) CarryTurnsAtOnce(setting int, set bool) (int, error) {
	if !set {
		setting = oldDelegatedAtOnce
	}
	var carried int
	err := q.tx(func(tx *sql.Tx) error {
		var done string
		switch err := tx.QueryRow(`SELECT value FROM meta WHERE key = ?`, carriedKey).Scan(&done); {
		case err == nil:
			return nil
		case !errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("queue: read meta: %w", err)
		}
		rows, err := tx.Query(`SELECT id, capacity FROM runners WHERE at_once IS NULL`)
		if err != nil {
			return fmt.Errorf("queue: read runners: %w", err)
		}
		type row struct {
			id  string
			cap int
		}
		var all []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.cap); err != nil {
				rows.Close()
				return fmt.Errorf("queue: read runners: %w", err)
			}
			all = append(all, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("queue: read runners: %w", err)
		}
		for _, r := range all {
			capSet := r.cap >= 1 && r.cap < oldNoCapacity
			if !set && !capSet {
				continue // neither was set: the machine's default holds
			}
			n := setting
			if capSet {
				n = min(n, r.cap)
			}
			n = min(max(n, 1), MaxTurnsAtOnce)
			if _, err := tx.Exec(`UPDATE runners SET at_once = ? WHERE id = ?`, n, r.id); err != nil {
				return fmt.Errorf("queue: write runner: %w", err)
			}
			carried++
		}
		if _, err := tx.Exec(`INSERT INTO meta(key, value) VALUES(?, ?)`, carriedKey, strconv.FormatInt(nanos(q.now()), 10)); err != nil {
			return fmt.Errorf("queue: write meta: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return carried, nil
}
