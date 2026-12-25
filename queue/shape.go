package queue

// The shape of control's data: one row of meta, written as the file is made. A
// file of another shape is not read. A program the person runs once gives a
// file of 0.7.4 this one (tools/upgrade075), and a file with no such row is
// from before 0.7.3, the first to name one.
//
// What changed in 0.7.5 is not in this file's tables: the record says where
// each session works and which are removed, and each agent's key there was
// before holds forbid removeSession.

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ShapeKey and Shape are the row of meta that says a jobs.db has this shape.
// ShapeBefore is the one the upgrade program takes.
const (
	ShapeKey    = "shape"
	Shape       = "0.7.5"
	ShapeBefore = "0.7.4"
)

var (
	// ErrNotUpgraded: the file is of ShapeBefore.
	ErrNotUpgraded = errors.New("queue: the data is of " + ShapeBefore)
	// ErrTooOld: the file is from before ShapeBefore.
	ErrTooOld = errors.New("queue: the data is from before " + ShapeBefore)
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
	case ShapeBefore:
		return false, ErrNotUpgraded
	case "", "0.7.3":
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
