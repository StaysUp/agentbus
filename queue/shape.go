package queue

// The shape of control's data: one row of meta, written as the file is made. A
// file of another shape is not read, and nothing here upgrades one: the release
// a shape came with ships the program that does.

import (
	"database/sql"
	"errors"
	"fmt"
)

// ShapeKey and Shape are the row of meta that says a jobs.db has this shape.
const (
	ShapeKey = "shape"
	Shape    = "0.7.6"
)

var (
	// ErrTooOld: the file is from before Shape.
	ErrTooOld = errors.New("queue: the data is from before " + Shape)
	// ErrOtherShape: the file names a shape this build does not know, such as
	// a later release's.
	ErrOtherShape = errors.New("queue: the data is of a release this one does not know")
)

// CheckShape says which of these errors holds for the file at path, which is
// there, or nil. It changes nothing.
func CheckShape(path string) error {
	db, err := OpenFile(path, true)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = shapeOf(db)
	return err
}

// shapeOf says whether the file is empty, or why it is not of this shape.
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
	switch v {
	case Shape:
		return false, nil
	case "", "0.7.3", "0.7.4":
		return false, ErrTooOld
	}
	return false, ErrOtherShape
}

// shape marks an empty file as one of this shape, before any other table is
// made, and refuses one of another shape.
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

// HoldsMemory says an agent in the file at path, which CheckShape passed, still has
// its texts in its row, in the field memory of 0.7.8 to 0.8.2. Nothing else reads
// that field but tools/upgrade083, which makes files of them: control does not start
// on such a file, since the agent would lose them at its next edit. A removed
// agent is never edited, so its row may keep them. It changes nothing.
func HoldsMemory(path string) (bool, error) {
	db, err := OpenFile(path, true)
	if err != nil {
		return false, err
	}
	defer db.Close()
	var is bool
	// A file whose first start was cut short has no agents yet.
	if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'agents')`).Scan(&is); err != nil || !is {
		return false, err
	}
	err = db.QueryRow(`SELECT EXISTS (SELECT 1 FROM agents WHERE state = '' AND COALESCE(json_extract(data, '$.memory'), '{}') != '{}')`).Scan(&is)
	if err != nil {
		return false, fmt.Errorf("queue: read agents: %w", err)
	}
	return is, nil
}
