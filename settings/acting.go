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

// addColumns gives tables made by an older release the columns added
// since: on changes, actor (0.6.16) and package (0.7.0); on agents, version
// (0.7.1), which reads 0 on a row stored before it.
func addColumns(db *sql.DB) error {
	for _, t := range []struct {
		table, decl string
		cols        []string
	}{
		{"changes", "TEXT NOT NULL DEFAULT ''", []string{"actor", "package"}},
		{"agents", "INTEGER NOT NULL DEFAULT 0", []string{"version"}},
	} {
		has, err := columns(db, t.table)
		if err != nil {
			return err
		}
		for _, col := range t.cols {
			if has[col] {
				continue
			}
			if _, err := db.Exec(`ALTER TABLE ` + t.table + ` ADD COLUMN ` + col + ` ` + t.decl); err != nil {
				return fmt.Errorf("add %s.%s: %w", t.table, col, err)
			}
		}
	}
	return nil
}

// columns are the names of table's columns.
func columns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	has := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		has[n] = true
	}
	return has, rows.Err()
}
