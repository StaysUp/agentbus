package store

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
)

// RecordShape says a record has the shape this package reads: PRAGMA
// user_version of its file. A record from before 0.8.0 has 0 there. A new file
// gets it before anything else is written, so a file with something in it and
// no such number is an older one. Nothing here upgrades one: tools/upgrade080
// does, once.
const RecordShape = 1

var (
	// ErrOldShape: the record is from before 0.8.0.
	ErrOldShape = errors.New("store: the record is from before agentbus 0.8.0")
	// ErrOtherShape: a later release wrote the record.
	ErrOtherShape = errors.New("store: the record is of a release this one does not know")
)

// CheckShape says which of these errors holds for the record at path, or nil
// for one of this shape and where there is none yet. It writes nothing, not
// even the files SQLite keeps beside a record: it reads the file's own first
// page, where the number is from the first write on.
func CheckShape(path string) error {
	_, err := checkShape(path)
	return err
}

// checkShape is CheckShape, and says whether there is no record there yet.
func checkShape(path string) (isNew bool, err error) {
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) || err == nil && fi.Size() == 0 {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: the record %s cannot be read", path)
	}
	q := url.Values{}
	q.Add("mode", "ro")
	q.Add("immutable", "1")
	// A service may be moving its write-ahead log into the file now, its first
	// page before the pages that one counts. SQLite calls a file shorter than
	// it says malformed, but not on a connection with this setting, its own for
	// reading damaged files. Only the first page is read here, and nothing can
	// be written (mode=ro). Reading the page without SQLite would not do:
	// closing the file would drop the locks this process's own store has on it.
	q.Add("_pragma", "writable_schema(1)")
	db, err := sql.Open("sqlite", fileURI(path, q))
	if err != nil {
		return false, fmt.Errorf("store: open: %w", err)
	}
	defer db.Close()
	return false, shapeOf(db)
}

func shapeOf(q querier) error {
	var v int64
	if err := q.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return fmt.Errorf("store: read the record's shape: %w", err)
	}
	switch v {
	case RecordShape:
		return nil
	case 0:
		return ErrOldShape
	}
	return ErrOtherShape
}

// markNew writes RecordShape into a record that is not there yet (checkShape), as its first
// write and before the write-ahead log is on, so the file itself holds it.
func markNew(path string) error {
	db, err := sql.Open("sqlite", fileURI(path, nil))
	if err != nil {
		return fmt.Errorf("store: open: %w", err)
	}
	defer db.Close()
	if _, err := db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, RecordShape)); err != nil {
		return fmt.Errorf("store: make the record: %w", err)
	}
	return nil
}
