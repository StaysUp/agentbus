// Package workspace is the format of a folder's files and of what changed
// in it: a Snapshot of every file by size, modification time, mode and hash,
// and the Changes between two of them that a job's result carries. Package
// isolation keeps a session's checkpoints in this format and computes every
// job's changes from them; package queue and the API read the Changes back.
// Nothing here runs git or any other program.
package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Limits of one Snapshot and of the changes kept in a result.
const (
	MaxSnapshotFiles = 200000
	MaxChanges       = 1000
)

// entry is one file of a Snapshot.
type entry struct {
	size    int64
	mode    fs.FileMode
	modTime int64
	hash    string
}

// Racy: a file whose modification or change time is this close to when a
// Snapshot was taken may change again without its time changing, since a file
// clock ticks coarsely (every few milliseconds on Linux). The next Walk
// hashes it again rather than trust its size and time.
const Racy = 2 * time.Second

// Snapshot is a workspace's files, by slash-separated path from its root.
type Snapshot struct {
	files     map[string]entry
	taken     int64 // when the walk began, in Unix nanoseconds; 0 if not known
	truncated bool  // MaxSnapshotFiles was reached
}

// Hasher answers the hash of a regular file or a symbolic link that Walk
// found, at path, rel from the root. An empty hash records the file as not
// hashed. An error leaves the file out, as an unreadable file is left out.
type Hasher func(rel, path string, info fs.FileInfo) (string, error)

// Hash is the Hasher Walk uses by default: a file's content, a link's target.
func Hash(rel, path string, info fs.FileInfo) (string, error) {
	return HashContext(context.Background(), rel, path, info)
}

// HashContext is Hash that stops with ctx's error when ctx ends, within one
// piece of a big file.
func HashContext(ctx context.Context, _, path string, info fs.FileInfo) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		return hashBytes([]byte("link:" + target)), nil
	}
	return hashFile(ctx, path)
}

// Walk records every file under root. A file that Keeps says is still the one
// prev records keeps prev's hash, even an empty one; every other file is
// passed to hash. A nil hash is Hash. Every .git, at any depth (a folder in
// a repo, a file in a worktree or a submodule), is skipped. A symbolic link is recorded by its target,
// never followed. A folder it could not list is a *NotListed, as List says,
// with the snapshot of everything else.
func Walk(root string, prev *Snapshot, hash Hasher) (*Snapshot, error) {
	return WalkLeave(root, prev, hash, nil)
}

// WalkLeave is Walk that leaves out each path leave holds, with all it
// holds, as List does.
func WalkLeave(root string, prev *Snapshot, hash Hasher, leave Leave) (*Snapshot, error) {
	if hash == nil {
		hash = Hash
	}
	s := &Snapshot{files: map[string]entry{}, taken: time.Now().UnixNano()}
	list, truncated, err := List(root, true, MaxSnapshotFiles, leave)
	if err != nil && !errors.Is(err, ErrNotListed) {
		return nil, err
	}
	unlisted := err
	// The files past the limit are a matter of which folder was read first:
	// a truncated snapshot is never applied.
	s.truncated = truncated
	for _, it := range list {
		info := it.Info
		if info.IsDir() || (info.Mode()&fs.ModeSymlink == 0 && !info.Mode().IsRegular()) {
			continue // a folder; a socket, a device: not a file of the work
		}
		if len(s.files) >= MaxSnapshotFiles {
			s.truncated = true
			break
		}
		e := entry{size: info.Size(), mode: info.Mode(), modTime: info.ModTime().UnixNano()}
		if old, ok := prevFile(prev, it.Rel); ok && Keeps(old, info, prev.taken) {
			e.hash = old.Hash
		} else {
			h, err := hash(it.Rel, it.Path, info)
			if Stopped(err) {
				return nil, err // a stop fails the walk: no file is left out for it
			}
			if err != nil {
				continue // unreadable: left out
			}
			e.hash = h
		}
		s.files[it.Rel] = e
	}
	return s, unlisted
}

// WalkParallel is Walk with the hashes taken on several goroutines at once,
// at most workers (0: one per CPU): reading a file costs more than hashing
// it, and a disk answers several reads at once. hash must be safe to call
// from several goroutines. A folder it could not list is a *NotListed, as
// in Walk.
func WalkParallel(root string, prev *Snapshot, hash Hasher, workers int) (*Snapshot, error) {
	if hash == nil {
		hash = Hash
	}
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	s := &Snapshot{files: map[string]entry{}, taken: time.Now().UnixNano()}
	list, truncated, err := List(root, true, MaxSnapshotFiles, nil)
	if err != nil && !errors.Is(err, ErrNotListed) {
		return nil, err
	}
	unlisted := err
	s.truncated = truncated
	type job struct {
		rel, path string
		info      fs.FileInfo
		e         entry
		ok        bool
		err       error
	}
	var todo []*job
	for _, it := range list {
		info := it.Info
		if info.IsDir() || (info.Mode()&fs.ModeSymlink == 0 && !info.Mode().IsRegular()) {
			continue
		}
		if len(s.files)+len(todo) >= MaxSnapshotFiles {
			s.truncated = true
			break
		}
		e := entry{size: info.Size(), mode: info.Mode(), modTime: info.ModTime().UnixNano()}
		if old, ok := prevFile(prev, it.Rel); ok && Keeps(old, info, prev.taken) {
			e.hash = old.Hash
			s.files[it.Rel] = e
			continue
		}
		todo = append(todo, &job{rel: it.Rel, path: it.Path, info: info, e: e})
	}
	var wg sync.WaitGroup
	next := make(chan *job)
	for range min(workers, max(1, len(todo))) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range next {
				if h, err := hash(j.rel, j.path, j.info); err == nil {
					j.e.hash, j.ok = h, true
				} else {
					j.err = err
				}
			}
		}()
	}
	for _, j := range todo {
		next <- j
	}
	close(next)
	wg.Wait()
	for _, j := range todo {
		if Stopped(j.err) {
			return nil, j.err
		}
		if j.ok {
			s.files[j.rel] = j.e
		}
	}
	return s, unlisted
}

// Stopped says whether err is a stop (a context ended), which fails a walk,
// rather than a file that could not be read, which a walk leaves out.
func Stopped(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// FormatTimes is each file's modification time, one "<unix nanoseconds>
// <path>" a line: what a copy built from a snapshot sets its files' times
// to, so a build tool sees the times the folder had. They are not part of
// the snapshot id.
func FormatTimes(s *Snapshot) []byte {
	var b strings.Builder
	for _, rel := range s.Paths() {
		e := s.files[rel]
		b.WriteString(strconv.FormatInt(e.modTime, 10))
		b.WriteByte(' ')
		b.WriteString(rel)
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

// ParseTimes reads what FormatTimes writes.
func ParseTimes(b []byte) map[string]int64 {
	out := map[string]int64{}
	for _, line := range strings.Split(string(b), "\n") {
		t, rel, ok := strings.Cut(line, " ")
		if !ok || rel == "" {
			continue
		}
		n, err := strconv.ParseInt(t, 10, 64)
		if err != nil {
			continue
		}
		out[rel] = n
	}
	return out
}

// File is one file of a Snapshot. Hash is the SHA-256 of its content, or of
// "link:" and its target for a symbolic link. An empty Hash is a file not
// hashed: package isolation records a copy's first state by size,
// modification time and mode only.
type File struct {
	Size    int64       `json:"size"`
	Mode    fs.FileMode `json:"mode"`
	ModTime int64       `json:"mtime"`
	Hash    string      `json:"sha256"`
}

// File is the file at rel, a slash-separated path from the root.
func (s *Snapshot) File(rel string) (File, bool) {
	e, ok := s.files[rel]
	return File{Size: e.size, Mode: e.mode, ModTime: e.modTime, Hash: e.hash}, ok
}

// Paths are the snapshot's files, sorted.
func (s *Snapshot) Paths() []string {
	out := make([]string, 0, len(s.files))
	for p := range s.files {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// Set records f at rel, such as the hash of a copy taken after the walk.
func (s *Snapshot) Set(rel string, f File) {
	s.files[rel] = entry{size: f.Size, mode: f.Mode, modTime: f.ModTime, hash: f.Hash}
}

// Delete leaves rel out of the snapshot.
func (s *Snapshot) Delete(rel string) { delete(s.files, rel) }

// DeleteUnder leaves out every file inside the folder dir.
func (s *Snapshot) DeleteUnder(dir string) {
	prefix := dir + "/"
	for p := range s.files {
		if strings.HasPrefix(p, prefix) {
			delete(s.files, p)
		}
	}
}

// Empty is a snapshot with no files, to fill with Set, taken now.
func Empty() *Snapshot { return &Snapshot{files: map[string]entry{}, taken: time.Now().UnixNano()} }

// Keeps says whether the file of info is still the file old records in a
// snapshot taken at taken (Unix nanoseconds), so it keeps old's hash: its
// size, modification time and mode are old's, and neither its modification
// time nor its change time is within Racy of taken, or after. A write, a
// rename, a link or a change of mode sets the change time to now, which no
// program can set back, so a file moved over a twin of the same size and
// time, or edited with its time put back (touch -r, cp -p, rsync -t), is not
// kept. Where the system keeps no change time the modification time stands
// for it. A snapshot whose time is not known (taken 0) trusts every time, as
// one written before it was recorded.
func Keeps(old File, info fs.FileInfo, taken int64) bool {
	if info.Size() != old.Size || info.Mode() != old.Mode || info.ModTime().UnixNano() != old.ModTime {
		return false
	}
	return taken == 0 || max(old.ModTime, changeTime(info)) < taken-int64(Racy)
}

// SetTaken sets when s was taken, as Walk does when it begins.
func (s *Snapshot) SetTaken(t time.Time) { s.taken = t.UnixNano() }

// Taken is when s was taken, in Unix nanoseconds; 0 if not known.
func (s *Snapshot) Taken() int64 { return s.taken }

// SetTruncated marks s as missing files past MaxSnapshotFiles.
func (s *Snapshot) SetTruncated() { s.truncated = true }

// Len is the number of files.
func (s *Snapshot) Len() int { return len(s.files) }

// Truncated: the walk stopped at MaxSnapshotFiles, so files are missing.
func (s *Snapshot) Truncated() bool { return s.truncated }

// Changed are the paths whose file differs between s and o, by hash or
// mode, or that only one of them has, sorted.
func (s *Snapshot) Changed(o *Snapshot) []string {
	var out []string
	for p, e := range s.files {
		if f, ok := o.files[p]; !ok || f.hash != e.hash || f.mode != e.mode {
			out = append(out, p)
		}
	}
	for p := range o.files {
		if _, ok := s.files[p]; !ok {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// snapshotJSON is a Snapshot as it is kept on disk.
type snapshotJSON struct {
	Files     map[string]File `json:"files"`
	Taken     int64           `json:"taken,omitempty"`
	Truncated bool            `json:"truncated,omitempty"`
}

func (s *Snapshot) MarshalJSON() ([]byte, error) {
	j := snapshotJSON{Files: make(map[string]File, len(s.files)), Taken: s.taken, Truncated: s.truncated}
	for p := range s.files {
		j.Files[p], _ = s.File(p)
	}
	return json.Marshal(j)
}

func (s *Snapshot) UnmarshalJSON(b []byte) error {
	var j snapshotJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	*s = Snapshot{files: make(map[string]entry, len(j.Files)), taken: j.Taken, truncated: j.Truncated}
	for p, f := range j.Files {
		s.Set(p, f)
	}
	return nil
}

// HashOf hashes the file at p as Walk does, without following a symbolic
// link. A missing file is fs.ErrNotExist; a folder or a device is an error.
func HashOf(p string) (string, fs.FileMode, error) {
	info, err := os.Lstat(p)
	if err != nil {
		return "", 0, err
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(p)
		if err != nil {
			return "", 0, err
		}
		return hashBytes([]byte("link:" + target)), info.Mode(), nil
	case info.Mode().IsRegular():
		h, err := hashFile(context.Background(), p)
		return h, info.Mode(), err
	}
	return "", info.Mode(), errors.New("not a file")
}

func prevFile(prev *Snapshot, rel string) (File, bool) {
	if prev == nil {
		return File{}, false
	}
	return prev.File(rel)
}

func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// hashPiece is how much of a file hashFile reads between two looks at ctx.
const hashPiece = 32 << 20

func hashFile(ctx context.Context, p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, err := io.CopyN(h, f, hashPiece)
		if err == io.EOF || (err == nil && n < hashPiece) {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Change is one file that differs between the start and the end of a job.
type Change struct {
	Path   string `json:"path"`
	Change string `json:"change"` // added, modified or deleted
	// Size and SHA256 are the file at the end; for a deleted file, at the
	// start.
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	// SHA256Before is the file at the start; empty for an added file.
	SHA256Before string `json:"sha256_before,omitempty"`
	// Content: the whole file at the end, when it is small UTF-8 text.
	Content *string `json:"content,omitempty"`
	// Diff: this file's unified diff from the turn's start to its end, when
	// both sides are small text and its earlier content is kept.
	// DiffLeftOut: the content changed and no diff is here (binary, a link,
	// too big, past the budget, or not kept).
	Diff        *string `json:"diff,omitempty"`
	DiffLeftOut bool    `json:"diff_left_out,omitempty"`
	// Kind and OldKind: "file" or "link" at the end and start of the turn,
	// when either side is a symbolic link. LinkTarget and OldLinkTarget hold
	// where the link points (at most 64 KiB).
	Kind          string `json:"kind,omitempty"`
	OldKind       string `json:"old_kind,omitempty"`
	LinkTarget    string `json:"link_target,omitempty"`
	OldLinkTarget string `json:"old_link_target,omitempty"`
}

// Changes is what a job changed in its workspace: the difference between
// two checkpoints of it (package isolation).
type Changes struct {
	// Kind is always snapshot: the files were compared by their hashes.
	Kind  string   `json:"kind"`
	Files []Change `json:"files"`
	// Count is every change; Files holds at most MaxChanges of them.
	Count     int  `json:"count"`
	Truncated bool `json:"truncated,omitempty"`
	// Partial: taken while the turn may still run, so it may miss changes
	// made after it.
	Partial bool `json:"partial,omitempty"`
	// Error: the end of the job's workspace could not be read.
	Error string `json:"error,omitempty"`
	// ContentLeftOut: some small text files have no content here, to keep
	// the result small.
	ContentLeftOut bool `json:"content_left_out,omitempty"`
	// DiffsCut: some files' diffs were left out because all diffs together
	// passed their budget, or to keep the result small.
	DiffsCut bool `json:"diffs_cut,omitempty"`
	// From and To, in an isolated session: the checkpoints the changes are
	// between, which an apply names. The same name twice: the turn changed
	// nothing. Empty for a folder used as it is, which cannot be applied.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// KindSnapshot is every Changes' Kind.
const KindSnapshot = "snapshot"

// Limits of the contents a result carries.
const (
	MaxContent = 8 << 10 // a small text file's content
	// MaxContents bounds the content of all files together, so a job that
	// writes many small files still has a result that can be sent.
	MaxContents = 256 << 10
)

// Diff lists the changes from before to after, sorted by path, with each
// small text file's content at the end read by read, such as from a
// checkpoint's own copy of it. read answers at most max bytes, or false; a
// nil read gives no contents.
func Diff(before, after *Snapshot, read func(rel string, max int) ([]byte, bool)) Changes {
	c := Changes{Kind: KindSnapshot, Files: []Change{}, Truncated: before.truncated || after.truncated}
	for p, e := range after.files {
		old, ok := before.files[p]
		switch {
		case !ok:
			ch := Change{Path: p, Change: "added", Size: e.size, SHA256: e.hash}
			if e.mode&fs.ModeSymlink != 0 {
				ch.Kind = "link"
			}
			c.Files = append(c.Files, ch)
		case old.hash != e.hash || old.mode != e.mode:
			ch := Change{Path: p, Change: "modified", Size: e.size, SHA256: e.hash, SHA256Before: old.hash}
			if old.mode&fs.ModeSymlink != 0 || e.mode&fs.ModeSymlink != 0 {
				ch.OldKind = kindName(old.mode)
				ch.Kind = kindName(e.mode)
			}
			c.Files = append(c.Files, ch)
		}
	}
	for p, e := range before.files {
		if _, ok := after.files[p]; !ok {
			ch := Change{Path: p, Change: "deleted", Size: e.size, SHA256: e.hash, SHA256Before: e.hash}
			if e.mode&fs.ModeSymlink != 0 {
				ch.OldKind = "link"
			}
			c.Files = append(c.Files, ch)
		}
	}
	sort.Slice(c.Files, func(i, j int) bool { return c.Files[i].Path < c.Files[j].Path })
	c.Count = len(c.Files)
	if len(c.Files) > MaxChanges {
		c.Files, c.Truncated = c.Files[:MaxChanges], true
	}
	budget := MaxContents
	for i := range c.Files {
		f := &c.Files[i]
		if f.Change == "deleted" || f.Size > MaxContent {
			continue
		}
		if f.Size > int64(budget) || read == nil {
			c.ContentLeftOut = true
			continue
		}
		if b, ok := read(f.Path, budget); ok && isText(b) {
			t := string(b)
			f.Content = &t
			budget -= len(b)
		}
	}
	return c
}

// Fit shrinks c until its JSON is at most max bytes: first the files'
// content goes, then each file's own diff, then files from the end of the
// list. What was left out is marked: ContentLeftOut, DiffLeftOut, Truncated.
// Count stays the whole count.
func (c *Changes) Fit(max int) {
	size := func() int { b, _ := json.Marshal(c); return len(b) }
	if size() <= max {
		return
	}
	for i := range c.Files {
		if c.Files[i].Content != nil {
			c.Files[i].Content, c.ContentLeftOut = nil, true
		}
	}
	if size() <= max {
		return
	}
	for i := range c.Files {
		if c.Files[i].Diff != nil {
			c.Files[i].Diff, c.Files[i].DiffLeftOut, c.DiffsCut = nil, true, true
		}
	}
	for len(c.Files) > 0 && size() > max {
		c.Files, c.Truncated = c.Files[:len(c.Files)/2], true
	}
}

// isText: valid UTF-8 with no NUL byte.
func isText(b []byte) bool {
	return bytes.IndexByte(b, 0) < 0 && utf8.Valid(b)
}

func kindName(m fs.FileMode) string {
	if m&fs.ModeSymlink != 0 {
		return "link"
	}
	return "file"
}

// Join is the changes of several segments of one turn, oldest first, as
// one: a turn whose agent took in the folder's changes while it ran has its
// own edits before and after each merge, and only those are its changes.
// A path in several segments is one change, read from where it stood at its
// first segment's start and its last one's end, with each segment's diff in
// order: added when it was not there at the start and is at the end,
// deleted when it was there at the start and is not at the end, modified
// when it is there at both. A path there at neither end (added, then
// removed) is no change. A deleted file's size and hash are the start's:
// the start's hash is always known, its size only when its first segment
// removed it, else from startSize (nil: the last size seen).
//
// Count is every change: those listed, and those a truncated segment left
// out, each counted as its own (a path left out of two segments counts
// twice). Files holds at most MaxChanges of them, and Truncated says when
// any were left out.
func Join(parts []Changes, startSize func(path string) (int64, bool)) Changes {
	out := Changes{Kind: KindSnapshot, Files: []Change{}}
	type span struct {
		first, last Change
		diff        *string
		diffOut     bool
	}
	spans := map[string]*span{}
	omitted := 0
	for _, p := range parts {
		out.Truncated = out.Truncated || p.Truncated
		out.Partial = out.Partial || p.Partial
		out.ContentLeftOut = out.ContentLeftOut || p.ContentLeftOut
		out.DiffsCut = out.DiffsCut || p.DiffsCut
		if out.Error == "" {
			out.Error = p.Error
		}
		if p.Count > len(p.Files) {
			omitted += p.Count - len(p.Files)
		}
		for _, c := range p.Files {
			sp, seen := spans[c.Path]
			if !seen {
				spans[c.Path] = &span{first: c, last: c, diff: c.Diff, diffOut: c.DiffLeftOut}
				continue
			}
			sp.last = c
			switch {
			case sp.diff != nil && c.Diff != nil && !sp.diffOut:
				d := *sp.diff + *c.Diff
				sp.diff = &d
			default:
				sp.diff, sp.diffOut = nil, true
			}
		}
	}
	for path, sp := range spans {
		atStart := sp.first.Change != "added"
		atEnd := sp.last.Change != "deleted"
		startHash := sp.first.SHA256Before
		if sp.first.Change == "deleted" && startHash == "" {
			startHash = sp.first.SHA256
		}
		c := sp.last
		c.Diff, c.DiffLeftOut = sp.diff, sp.diffOut
		switch {
		case !atStart && !atEnd:
			continue
		case !atStart:
			c.Change, c.SHA256Before = "added", ""
			c.OldKind, c.OldLinkTarget = "", ""
			if c.Kind != "link" {
				c.Kind, c.LinkTarget = "", ""
			}
		case atEnd:
			c.Change, c.SHA256Before = "modified", startHash
			c.OldKind, c.OldLinkTarget = sp.first.OldKind, sp.first.OldLinkTarget
			if c.OldKind != "link" && c.Kind != "link" {
				c.OldKind, c.Kind, c.OldLinkTarget, c.LinkTarget = "", "", "", ""
			} else {
				if c.OldKind == "" {
					c.OldKind = "file"
				}
				if c.Kind == "" {
					c.Kind = "file"
				}
			}
		default:
			c.Change, c.SHA256, c.SHA256Before, c.Content = "deleted", startHash, startHash, nil
			c.Kind, c.LinkTarget = "", ""
			c.OldKind, c.OldLinkTarget = sp.first.OldKind, sp.first.OldLinkTarget
			if c.OldKind != "link" {
				c.OldKind, c.OldLinkTarget = "", ""
			}
			switch {
			case sp.first.Change == "deleted":
				c.Size = sp.first.Size
			case startSize != nil:
				if n, ok := startSize(path); ok {
					c.Size = n
				}
			}
		}
		out.Files = append(out.Files, c)
	}
	sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Path < out.Files[j].Path })
	out.Count = len(out.Files) + omitted
	if len(out.Files) > MaxChanges {
		out.Files, out.Truncated = out.Files[:MaxChanges], true
	}
	if out.Count > len(out.Files) {
		out.Truncated = true
	}
	return out
}
