package settings

import (
	"database/sql"
	"encoding/json"
	"fmt"
)

// Acting is the settings database written by one actor: every change it
// makes names by (Change.By), stored in the same transaction as the change,
// so its settings.changed event names who made it (his ruling, 2026-12-10,
// 0.6.16 recording). Reads are the database's own.
type Acting struct {
	*DB
	by json.RawMessage
}

// As is d written by the actor by, the record's event.By as JSON.
func (d *DB) As(by json.RawMessage) Acting { return Acting{DB: d, by: by} }

// SetPolicy is DB.SetPolicy, its change made by w's actor.
func (w Acting) SetPolicy(p Policy, match Version) (Policy, Version, error) {
	out, v, _, err := w.SetPolicyAt(p, match)
	return out, v, err
}

// ChangePolicy is DB.ChangePolicy, its change made by w's actor.
func (w Acting) ChangePolicy(change Policy, match Version) (Policy, Version, error) {
	out, v, _, err := w.ChangePolicyAt(change, match)
	return out, v, err
}

// SetInstructions is DB.SetInstructions, its change made by w's actor.
func (w Acting) SetInstructions(text string, match Version) (Version, error) {
	v, _, err := w.SetInstructionsAt(text, match)
	return v, err
}

// As is s written by by: the database's own Acting when s is one, else s
// (a runner's remote store, which writes nothing).
func As(s Store, by json.RawMessage) Store {
	if d, ok := s.(*DB); ok {
		return d.As(by)
	}
	return s
}

// addChangesColumns gives a changes table made by an older release the
// columns added since: actor (0.6.16) and package (0.7.0).
func addChangesColumns(db *sql.DB) error {
	rows, err := db.Query(`SELECT name FROM pragma_table_info('changes')`)
	if err != nil {
		return err
	}
	has := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		has[n] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, col := range []string{"actor", "package"} {
		if has[col] {
			continue
		}
		if _, err := db.Exec(`ALTER TABLE changes ADD COLUMN ` + col + ` TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add %s: %w", col, err)
		}
	}
	return nil
}
