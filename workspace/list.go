package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unicode"
)

// Entry is one file or folder List found: Rel is slash-separated from the
// root, Path the full path, Info its Lstat.
type Entry struct {
	Rel, Path string
	Info      fs.FileInfo
}

// ErrNotListed: a folder under the root could not be listed, or an entry in
// it could not be looked at, so what it holds is not known.
var ErrNotListed = errors.New("a folder could not be listed, so what it holds is not known")

// NotListed is ErrNotListed with the folders it names, by slash path from
// the root, sorted. Its text is ErrNotListed's: it names no path.
type NotListed struct{ Folders []string }

func (e *NotListed) Error() string        { return ErrNotListed.Error() }
func (e *NotListed) Is(target error) bool { return target == ErrNotListed }

// IsDotGit says whether name is .git as a disk may read it: in any case, and
// with any of the characters HFS+ ignores in a name (zero-width joiners,
// direction marks, a byte order mark) left out, as git's own is_hfs_dotgit
// reads it. git never records a path through such a name, at any depth and on
// every disk (its verify_path), so none is ever a file of the work: a snapshot
// never holds one, and an apply never writes or removes one (Between).
func IsDotGit(name string) bool {
	const want = ".git"
	i := 0
	for _, r := range name {
		if hfsIgnored(r) {
			continue
		}
		if i == len(want) || r > unicode.MaxASCII || unicode.ToLower(r) != rune(want[i]) {
			return false
		}
		i++
	}
	return i == len(want)
}

// hfsIgnored says whether HFS+ leaves r out when it compares names: the list
// git checks (utf8.c, next_hfs_char).
func hfsIgnored(r rune) bool {
	switch {
	case r >= 0x200c && r <= 0x200f, // zero-width non-joiner and joiner, direction marks
		r >= 0x202a && r <= 0x202e, // direction embeddings and overrides
		r >= 0x206a && r <= 0x206f, // shaping and digit controls
		r == 0xfeff:                // zero-width no-break space
		return true
	}
	return false
}

// InDotGit says whether the slash path rel is a .git or under one, at any
// depth.
func InDotGit(rel string) bool {
	for _, part := range strings.Split(rel, "/") {
		if IsDotGit(part) {
			return true
		}
	}
	return false
}

// Leave is a set of paths, slash-separated from a walk's root, that the walk
// leaves out with all they hold, never listing them: the folders a copy's
// Base could not list (package isolation). A nil Leave leaves out nothing.
type Leave map[string]bool

// LeaveOf is the Leave of paths.
func LeaveOf(paths []string) Leave {
	if len(paths) == 0 {
		return nil
	}
	l := make(Leave, len(paths))
	for _, p := range paths {
		l[p] = true
	}
	return l
}

// List finds every file and folder under root, in no set order, reading
// several folders at once: a stat of each entry is most of a walk's cost,
// and a disk answers several at once faster than one after another. A
// symbolic link is listed, never followed. Every .git, at any depth and in
// any case (IsDotGit), is left out with all it holds when skipGit, and each
// path leave holds with all it holds. Past limit
// files (not folders) it stops, and truncated is true. A folder or an
// entry gone during the walk is left out.
//
// A folder under root it cannot list, or one holding an entry it cannot
// look at, is a *NotListed naming it, with out holding everything but what
// such a folder holds (the folder itself is listed): a caller that records
// what a folder holds decides what the folder is, and a caller that only
// reads may go on with out. Root itself is any other error, and out is nil.
func List(root string, skipGit bool, limit int, leave Leave) ([]Entry, bool, error) {
	return list(root, skipGit, limit, leave, (*os.Root).Lstat)
}

func list(root string, skipGit bool, limit int, leave Leave, lstat func(*os.Root, string) (fs.FileInfo, error)) (out []Entry, truncated bool, err error) {
	rt, err := os.OpenRoot(root)
	if err != nil {
		return nil, false, err
	}
	defer rt.Close()
	type result struct {
		dir     Entry
		entries []Entry
		files   int
		full    bool
		err     error
	}

	remaining := max(0, limit)
	var slots atomic.Int64
	slots.Store(int64(remaining))
	reserve := func() bool {
		for n := slots.Load(); n > 0; n = slots.Load() {
			if slots.CompareAndSwap(n, n-1) {
				return true
			}
		}
		return false
	}

	stop := make(chan struct{})
	read := func(dir Entry) result {
		r := result{dir: dir}
		select {
		case <-stop:
			return r
		default:
		}
		folder := rt
		if dir.Rel != "" {
			var err error
			folder, err = rt.OpenRoot(filepath.FromSlash(dir.Rel))
			if err != nil {
				r.err = err
				return r
			}
			defer folder.Close()
		}
		d, err := folder.Open(".")
		if err != nil {
			r.err = err
			return r
		}
		if dir.Info != nil {
			info, err := d.Stat()
			if err != nil || !os.SameFile(info, dir.Info) {
				d.Close()
				if err == nil {
					err = fs.ErrInvalid // the directory changed since it was listed
				}
				r.err = err
				return r
			}
		}
		names, err := d.Readdirnames(-1)
		d.Close()
		if err != nil {
			r.err = err
			return r
		}
		for _, name := range names {
			select {
			case <-stop:
				return r
			default:
			}
			rel := name
			if dir.Rel != "" {
				rel = dir.Rel + "/" + name
			}
			if skipGit && IsDotGit(name) || leave[rel] {
				continue
			}
			path := filepath.Join(dir.Path, name)
			if listPathTooLong(path) {
				r.err = &fs.PathError{Op: "lstat", Path: path, Err: syscall.ENAMETOOLONG}
				return r
			}
			info, err := lstat(folder, name)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				r.err = err
				return r
			}
			if !info.IsDir() {
				if !reserve() {
					r.full = true
					return r
				}
				r.files++
			}
			r.entries = append(r.entries, Entry{Rel: rel, Path: path, Info: info})
		}
		return r
	}

	var unlisted []string
	collect := func(r result) {
		if r.err != nil {
			slots.Add(int64(r.files))
			if !errors.Is(r.err, fs.ErrNotExist) {
				unlisted = append(unlisted, r.dir.Rel)
			}
			return
		}
		out = append(out, r.entries...)
		remaining -= r.files
	}

	r := read(Entry{Path: root})
	if r.err != nil {
		return nil, false, r.err
	}
	collect(r)
	truncated = r.full

	// The output already holds every child directory the caller can dispatch.
	next := 0
	pending := func() bool {
		for next < len(out) && !out[next].Info.IsDir() {
			next++
		}
		return next < len(out)
	}
	if truncated || !pending() {
		return out, truncated, nil
	}

	jobs := make(chan Entry)
	results := make(chan result)
	var wg sync.WaitGroup
	for range max(4, runtime.GOMAXPROCS(0)) {
		wg.Go(func() {
			for dir := range jobs {
				results <- read(dir)
			}
		})
	}

	var full []result
	fullFiles := 0
	active := 0
	for {
		if !truncated && len(full) > 0 {
			switch {
			case fullFiles == remaining:
				// Every slot belongs to a result we can keep. An extra file was seen.
				for _, r := range full {
					collect(r)
				}
				full = nil
				truncated = true
				close(stop)
			case active == 0:
				// A failed read returned slots. Retry the partial reads one at a time
				// so they can use the freed slots without competing for them again.
				retry := make([]Entry, len(full))
				for i, r := range full {
					retry[i] = r.dir
				}
				full = nil
				slots.Add(int64(fullFiles))
				fullFiles = 0
				for _, dir := range retry {
					r := read(dir)
					collect(r)
					if r.full {
						truncated = true
						break
					}
				}
			}
		}

		var send chan<- Entry
		var dir Entry
		if !truncated && len(full) == 0 && pending() {
			send = jobs
			dir = out[next]
		} else if active == 0 {
			break
		}
		select {
		case send <- dir:
			next++
			active++
		case r := <-results:
			active--
			if r.full && !truncated {
				full = append(full, r)
				fullFiles += r.files
			} else if r.err != nil || !truncated {
				collect(r)
			}
		}
	}
	close(jobs)
	wg.Wait()

	if len(unlisted) > 0 {
		sort.Strings(unlisted)
		return out, truncated, &NotListed{Folders: unlisted}
	}
	return out, truncated, nil
}
