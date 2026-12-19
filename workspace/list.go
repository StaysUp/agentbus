package workspace

import (
	"errors"
	"io/fs"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
)

// Entry is one file or folder List found: Rel is slash-separated from the
// root, Info its Lstat. It carries no full path: what List found is read
// through the os.Root it was found in (OpenIn), never by a path.
type Entry struct {
	Rel  string
	Info fs.FileInfo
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

// listWorkers is how many folders List reads at once.
func listWorkers() int { return max(4, runtime.GOMAXPROCS(0)) }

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
func List(root string, skipGit bool, limit int, leave Leave) (out []Entry, truncated bool, err error) {
	rt, err := os.OpenRoot(root)
	if err != nil {
		return nil, false, err
	}
	defer rt.Close()
	return ListIn(rt, skipGit, limit, leave)
}

// ListIn is List of the folder rt is opened on: every folder is read
// through rt, so a folder swapped for a link while it is walked is never
// followed out of it.
func ListIn(rt *os.Root, skipGit bool, limit int, leave Leave) (out []Entry, truncated bool, err error) {
	if fi, err := rt.Stat("."); err != nil || !fi.IsDir() {
		if err == nil {
			err = &fs.PathError{Op: "list", Path: rt.Name(), Err: fs.ErrInvalid}
		}
		return nil, false, err
	}
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		files    atomic.Int64
		stop     atomic.Bool
		unlisted []string // folders it could not list, under mu
		// rootErr is set by the root's visit, which runs before any other.
		rootErr error
		// A fixed number of goroutines read the folders, never one per folder:
		// a folder still to read waits in queued, not in a goroutine (#113).
		queued  = []Entry{{}}       // found and not yet read, under mu
		reading int                 // folders being read now, under mu
		turn    = sync.NewCond(&mu) // queued grew, or a read ended
	)
	// visit reads one folder and returns the folders in it.
	visit := func(e Entry) []Entry {
		rel := e.Rel
		var mine []Entry
		var subs []Entry
		d, err := dirIn(rt, rel, e.Info)
		if err == nil {
			var list []string
			list, err = names(d)
			for _, name := range list {
				r := name
				if rel != "" {
					r = rel + "/" + name
				}
				if skipGit && IsDotGit(name) || leave[r] {
					continue
				}
				info, lerr := d.Lstat(name)
				if errors.Is(lerr, fs.ErrNotExist) {
					continue // gone during the walk
				}
				if lerr != nil {
					err = lerr
					break
				}
				e := Entry{Rel: r, Info: info}
				mine = append(mine, e)
				if info.IsDir() {
					subs = append(subs, e)
				} else if files.Add(1) > int64(limit) {
					stop.Store(true)
					break
				}
			}
			d.Close()
		}
		switch {
		case err != nil && rel == "":
			rootErr = err // the root is its own error, whatever it is
			return nil
		case errors.Is(err, fs.ErrNotExist):
			return nil // gone during the walk
		case err != nil:
			// What it holds is not known: none of it is listed.
			mu.Lock()
			unlisted = append(unlisted, rel)
			mu.Unlock()
			return nil
		}
		mu.Lock()
		out = append(out, mine...)
		mu.Unlock()
		return subs
	}
	// work reads folders until none is left, or the walk stops.
	work := func() {
		mu.Lock()
		defer mu.Unlock()
		for {
			for len(queued) == 0 && reading > 0 {
				turn.Wait() // a read still going may find more
			}
			if len(queued) == 0 || stop.Load() {
				return
			}
			e := queued[len(queued)-1]
			queued = queued[:len(queued)-1]
			reading++
			mu.Unlock()
			subs := visit(e)
			mu.Lock()
			reading--
			queued = append(queued, subs...)
			turn.Broadcast()
		}
	}
	for range listWorkers() {
		wg.Go(work)
	}
	wg.Wait()
	if rootErr != nil {
		return nil, false, rootErr
	}
	if len(unlisted) > 0 {
		sort.Strings(unlisted)
		return out, stop.Load(), &NotListed{Folders: unlisted}
	}
	return out, stop.Load(), nil
}
