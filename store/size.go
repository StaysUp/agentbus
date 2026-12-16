package store

// The record's size, for the person to see before the disk fills
// (2026-12-14, research/2026-12-14-record-storage.md section 5): how much
// disk the store's file takes, how fast what it holds grows, and how much
// room is left on its disk. Control owns its data folder, so control reports
// it; nothing here deletes or shrinks anything.
//
// Growth is measured from samples of the bytes in use (pages not free), one
// a day, kept in one row of meta, record_size: at most sizeSamples of them,
// the oldest let go. Bytes in use, not the file's length: a file never
// shrinks (auto_vacuum is off), and the free pages inside it are used again
// before it grows.

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// LowDiskBytes is the free space under which the record's size carries a
// warning.
const LowDiskBytes = 8_000_000_000

// sizeSamples is how many daily samples of the bytes in use are kept.
const sizeSamples = 8

// RecordSize is the record's size and the room left beside it.
type RecordSize struct {
	DataFolder    string     `json:"data_folder" doc:"The folder that holds control's record."`
	FileBytes     int64      `json:"file_bytes" doc:"The disk the record's file takes now, with its write-ahead log, in bytes."`
	UsedBytes     int64      `json:"used_bytes" doc:"The bytes of the file in use. The rest, reusable_bytes, is free inside the file and is used again before the file grows."`
	ReusableBytes int64      `json:"reusable_bytes" doc:"The bytes free inside the file. The file never shrinks by itself."`
	GrowthPerDay  *int64     `json:"growth_per_day" doc:"How many bytes in use the record adds a day, averaged since measured_since. Null until control has measured it over an hour. It can be negative after something in the file was dropped, such as an old search index."`
	MeasuredSince *time.Time `json:"measured_since" doc:"When the oldest sample growth_per_day is measured from was taken; control keeps one a day, a week of them. Null with no sample yet."`
	FreeDiskBytes int64      `json:"free_disk_bytes" doc:"The free space on the disk that holds the data folder, in bytes."`
	LowDisk       bool       `json:"low_disk" doc:"True when free_disk_bytes is under 8 GB."`
	Warning       string     `json:"warning,omitempty" doc:"With low_disk: what the person reads, naming the free space and the data folder. AgentBus deletes nothing to make room."`
}

// ErrNoSize: a store opened read-only, or with no file, has no size to
// report.
var ErrNoSize = errors.New("store: this store reports no size")

// Size reports the record's size at now, and keeps a sample of it when the
// newest is a day old or there is none.
func (s *Store) Size(now time.Time) (RecordSize, error) {
	if s.path == "" {
		return RecordSize{}, ErrNoSize
	}
	out := RecordSize{DataFolder: filepath.Dir(s.path)}
	var pages, free, pageSize int64
	if err := s.r.QueryRow(`SELECT (SELECT page_count FROM pragma_page_count), (SELECT freelist_count FROM pragma_freelist_count),
		(SELECT page_size FROM pragma_page_size)`).Scan(&pages, &free, &pageSize); err != nil {
		return out, fmt.Errorf("store: read the record's size: %w", err)
	}
	out.UsedBytes, out.ReusableBytes = (pages-free)*pageSize, free*pageSize
	for _, p := range []string{s.path, s.path + "-wal"} {
		fi, err := os.Stat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return out, fmt.Errorf("store: read the record's size: %w", err)
		}
		out.FileBytes += fi.Size()
	}
	freeDisk := s.freeDisk
	if freeDisk == nil {
		freeDisk = diskFree
	}
	n, err := freeDisk(out.DataFolder)
	if err != nil {
		return out, fmt.Errorf("store: read the free disk: %w", err)
	}
	out.FreeDiskBytes = n

	samples, err := s.sizeSamples()
	if err != nil {
		return out, err
	}
	if len(samples) == 0 || now.Sub(samples[len(samples)-1].at) >= 24*time.Hour {
		// Best effort: on a full disk the write fails, and the report,
		// with its warning, matters more than the sample. The next read
		// tries again; the samples kept stay as they were.
		next := append(samples, sizeSample{now, out.UsedBytes})
		if len(next) > sizeSamples {
			next = next[len(next)-sizeSamples:]
		}
		if s.keepSizeSamples(next) == nil {
			samples = next
		}
	}
	if len(samples) == 0 {
		samples = []sizeSample{{now, out.UsedBytes}}
	}
	first := samples[0]
	out.MeasuredSince = &first.at
	if span := now.Sub(first.at); span >= time.Hour {
		g := int64(float64(out.UsedBytes-first.used) * float64(24*time.Hour) / float64(span))
		out.GrowthPerDay = &g
	}
	if out.FreeDiskBytes < LowDiskBytes {
		out.LowDisk = true
		out.Warning = "Only " + gigabytes(out.FreeDiskBytes) + " free on the disk that holds the record (" + out.DataFolder +
			"). Make room on that disk. AgentBus deletes nothing to make room."
	}
	return out, nil
}

type sizeSample struct {
	at   time.Time
	used int64
}

// sizeSamples reads the kept samples, oldest first: meta's record_size, a
// list of "unix-nanoseconds:bytes" apart by spaces. A row this build cannot
// read is no samples.
func (s *Store) sizeSamples() ([]sizeSample, error) {
	var v string
	err := s.r.QueryRow(`SELECT value FROM meta WHERE key = 'record_size'`).Scan(&v)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("store: read the record's size: %w", err)
	}
	var out []sizeSample
	for _, f := range strings.Fields(v) {
		a, b, ok := strings.Cut(f, ":")
		t, err1 := strconv.ParseInt(a, 10, 64)
		u, err2 := strconv.ParseInt(b, 10, 64)
		if !ok || err1 != nil || err2 != nil {
			return nil, nil
		}
		out = append(out, sizeSample{time.Unix(0, t).UTC(), u})
	}
	return out, nil
}

func (s *Store) keepSizeSamples(samples []sizeSample) error {
	f := make([]string, len(samples))
	for i, x := range samples {
		f[i] = strconv.FormatInt(x.at.UnixNano(), 10) + ":" + strconv.FormatInt(x.used, 10)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	if _, err := s.w.Exec(`INSERT INTO meta(key, value) VALUES('record_size', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, strings.Join(f, " ")); err != nil {
		return fmt.Errorf("store: keep the record's size: %w", err)
	}
	return nil
}

// diskFree is the free space, in bytes, on the disk that holds folder, as
// an unprivileged process may use it.
func diskFree(folder string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(folder, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

// DiskFree is the free space, in bytes, on the disk that holds folder, as
// an unprivileged process may use it: what the copy-and-swap rewrite checks
// before it writes (agentbus record compact).
func DiskFree(folder string) (int64, error) { return diskFree(folder) }

// gigabytes is n bytes in GB, one decimal.
func gigabytes(n int64) string {
	return strconv.FormatFloat(float64(n)/1e9, 'f', 1, 64) + " GB"
}
