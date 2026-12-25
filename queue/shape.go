package queue

// The shape of control's data. Since 0.7.3 jobs.db keeps the agents and gives
// each its key. Data from before has neither, and this build reads none of it:
// a program the person runs once makes it (tools/upgrade073). A file says it
// has the shape by one row of meta, written as the file is made, so a file with
// tables and no such row is from before.
//
// The mark says the agents and the keys are here, and no more. A table a later
// build of 0.7.3 adds, such as the integrations' (integrations.go), is made as
// the file is opened, so a file with the mark and without that table is whole
// from its next Open on. What such a build of main kept elsewhere is a fact of
// its own: IntegrationsFileKey.

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

// ShapeKey and Shape are the row of meta that says a jobs.db has this shape.
const (
	ShapeKey = "shape"
	Shape    = "0.7.3"
)

// IntegrationsFileKey is the row of meta that says which integrations.json was
// brought into this jobs.db: the SHA-256 of the file, in hex. Builds of main
// before 0.7.3 kept the integrations in that file; no release did. The one-time
// upgrade (tools/upgrade073) brings it in and writes the row, and the service
// does not start beside a file no row names.
const IntegrationsFileKey = "integrations.json"

// IntegrationsFilePath is where that file is in the data folder.
var IntegrationsFilePath = filepath.Join("integrations", "integrations.json")

// IntegrationsFile is that row of the jobs.db at path, "" for none. It changes
// nothing.
func IntegrationsFile(path string) (string, error) {
	db, err := OpenFile(path, true)
	if err != nil {
		return "", err
	}
	defer db.Close()
	var v string
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = ?`, IntegrationsFileKey).Scan(&v); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("queue: read meta: %w", err)
	}
	return v, nil
}

// ErrNotUpgraded: the file is from before 0.7.3.
var ErrNotUpgraded = errors.New("queue: the data is from before " + Shape)

// CheckShape says ErrNotUpgraded when the file at path, which is there, is
// from before 0.7.3. It changes nothing.
func CheckShape(path string) error {
	db, err := OpenFile(path, true)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = shapeOf(db)
	return err
}

// shapeOf says whether the file is empty, or ErrNotUpgraded.
func shapeOf(db rowReader) (empty bool, err error) {
	var tables, hasMeta int
	if err := db.QueryRow(`SELECT COUNT(*), COUNT(*) FILTER (WHERE name = 'meta') FROM sqlite_master WHERE type = 'table'`).Scan(&tables, &hasMeta); err != nil {
		return false, fmt.Errorf("queue: read tables: %w", err)
	}
	if tables == 0 {
		return true, nil
	}
	var v string
	if hasMeta > 0 {
		if err := db.QueryRow(`SELECT value FROM meta WHERE key = ?`, ShapeKey).Scan(&v); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("queue: read meta: %w", err)
		}
	}
	if v != Shape {
		return false, ErrNotUpgraded
	}
	return false, nil
}

// shape marks an empty file as one of this shape, before any other table is
// made, and refuses one from before.
func shape(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("queue: read tables: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	empty, err := shapeOf(tx)
	if err != nil || !empty {
		return err
	}
	if _, err := tx.Exec(`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("queue: create tables: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO meta(key, value) VALUES (?, ?)`, ShapeKey, Shape); err != nil {
		return fmt.Errorf("queue: write meta: %w", err)
	}
	return tx.Commit()
}

// newBuiltIns is builtInsTx at a start, below the live root if there is one.
func newBuiltIns(db *sql.DB, now time.Time) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("queue: make the built-in agents: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	root, err := rootOf(tx, DefaultTeam)
	if err != nil || root == "" {
		return err
	}
	if err := builtInsTx(tx, root, false, now); err != nil {
		return err
	}
	return tx.Commit()
}
