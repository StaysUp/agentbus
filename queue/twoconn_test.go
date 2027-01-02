package queue

import (
	"path/filepath"
	"testing"
)

// Two handles on one queue file, as control and a second process that writes
// to its database. A reads, B writes, then A writes: A's write would fail at
// once with "database is locked" (517, SQLITE_BUSY_SNAPSHOT), because what A
// read is out of date, and no busy timeout waits that out (TestXProcNoteLife on
// Ubuntu CI, 2026-11-28 to 2026-12-03). So a transaction takes the write lock
// as it begins, before it reads, and B can't write in between.
func TestTwoHandlesWriteWithoutLocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.db")
	open := func() *Queue {
		q, err := openRooted(path, nil, "own_0123456789abcdef")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { q.Close() })
		return q
	}
	a, b := open(), open()
	// B is refused at once where it would wait for the lock.
	if _, err := b.db.Exec(`PRAGMA busy_timeout = 0`); err != nil {
		t.Fatal(err)
	}
	const write = `INSERT INTO notes(team, session, turn, text, created) VALUES('` + DefaultTeam + `', 's', 't', 'a note', 0)`

	// 1. A begins, and reads.
	tx, err := a.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM notes`).Scan(&n); err != nil {
		t.Fatal(err)
	}

	// 2. B can't write: A has the lock.
	if _, err := b.db.Exec(write); err == nil {
		t.Error("B wrote between A's read and A's write")
	}

	// 3. A writes, and is done.
	if _, err := tx.Exec(write); err != nil {
		t.Fatalf("A's write after its read: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// 4. Now B can write.
	if _, err := b.db.Exec(write); err != nil {
		t.Errorf("B's write once A is done: %v", err)
	}
}
