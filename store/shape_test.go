package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// folderFiles is each file of dir and its bytes.
func folderFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range es {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

// A record of another shape is refused by every way in, and nothing in its
// folder changes: no lock file, no write-ahead log, not a byte of the record.
func TestARecordOfAnotherShapeIsRefused(t *testing.T) {
	for shape, want := range map[int]error{0: ErrOldShape, RecordShape + 1: ErrOtherShape} {
		dir := t.TempDir()
		path := filepath.Join(dir, "events.db")
		buildRecord(t, path, 2)
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(fmt.Sprintf(`PRAGMA user_version = %d; PRAGMA wal_checkpoint(TRUNCATE)`, shape)); err != nil {
			t.Fatal(err)
		}
		db.Close()
		if err := os.Remove(path + ".lock"); err != nil {
			t.Fatal(err)
		}
		before := folderFiles(t, dir)
		if len(before) != 1 {
			t.Fatalf("the folder holds %d files, want the record alone", len(before))
		}
		_, openErr := Open(path)
		_, readErr := OpenReadOnly(path)
		_, compactErr := Compact(path, path+".new", nil)
		_, verifyErr := VerifyCompact(path, path, nil)
		_, estimateErr := EstimateCompact(path)
		for name, err := range map[string]error{"CheckShape": CheckShape(path), "Open": openErr, "OpenReadOnly": readErr, "Compact": compactErr, "VerifyCompact": verifyErr, "EstimateCompact": estimateErr} {
			if !errors.Is(err, want) {
				t.Errorf("shape %d, %s: %v, want %v", shape, name, err, want)
			}
		}
		after := folderFiles(t, dir)
		if len(after) != 1 || after["events.db"] != before["events.db"] {
			t.Errorf("shape %d: the folder changed: %d files now", shape, len(after))
		}
	}
}

// A new record's own file says its shape from its first write on, while all
// the rest is still in the write-ahead log; and each copy of it says so too.
func TestANewRecordSaysItsShape(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.db")
	if err := CheckShape(path); err != nil {
		t.Fatalf("no record yet: %v", err)
	}
	s := open(t, path)
	if _, err := os.Stat(path + "-wal"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	alone := filepath.Join(t.TempDir(), "alone.db")
	if err := os.WriteFile(alone, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckShape(alone); err != nil {
		t.Errorf("the file without its write-ahead log: %v", err)
	}
	copied, compacted := filepath.Join(dir, "copy.db"), filepath.Join(dir, "compact.db")
	if err := s.CopyTo(copied); err != nil {
		t.Fatal(err)
	}
	if _, err := Compact(copied, compacted, nil); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, copied, compacted} {
		if err := CheckShape(p); err != nil {
			t.Errorf("%s: %v", filepath.Base(p), err)
		}
	}
}

// While a service moves its write-ahead log into the record, the file's first
// page is written before the pages it counts: for a moment it says more pages
// than there are. The shape is read all the same, right or wrong for this
// release. (2026-12-31, a gate run: a read beside a running control answered
// that the record was malformed.)
func TestTheShapeIsReadWhileTheFileGrows(t *testing.T) {
	for shape, want := range map[int]error{RecordShape: nil, 0: ErrOldShape, RecordShape + 1: ErrOtherShape} {
		path := filepath.Join(t.TempDir(), "events.db")
		buildRecord(t, path, 2)
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(fmt.Sprintf(`PRAGMA user_version = %d; PRAGMA wal_checkpoint(TRUNCATE)`, shape)); err != nil {
			t.Fatal(err)
		}
		var pages, pageSize int64
		if err := db.QueryRow(`SELECT (SELECT page_count FROM pragma_page_count), (SELECT page_size FROM pragma_page_size)`).Scan(&pages, &pageSize); err != nil {
			t.Fatal(err)
		}
		db.Close()
		for _, there := range []int64{pages - 1, 1} {
			if err := os.Truncate(path, there*pageSize); err != nil {
				t.Fatal(err)
			}
			if err := CheckShape(path); !errors.Is(err, want) {
				t.Errorf("shape %d, %d of %d pages there: %v, want %v", shape, there, pages, err, want)
			}
		}
	}
}
