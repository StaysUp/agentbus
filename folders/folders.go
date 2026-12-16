// Package folders is the machine's side of a folder's identity: the folders
// this machine's runner holds, each known to the control plane only by its reference.
// A reference is fld_ and 16 hex digits of the SHA-256 of the cleaned path,
// so the same folder always gets the same reference. The path never leaves
// this machine: the file folders.json in the data folder maps each
// reference back to it.
//
// The machine itself has an id (con_ and 16 hex digits), made once and kept
// in the same file, written under the key "machine". A job that names it goes
// only to the runner that reports it (queue.Take), so a session runs on its
// folder's machine. A runner that keeps its data folder keeps the id.
//
// The machine's runner is the file's one owner: it registers the folders a
// person types (a folder job) and reports each to control by reference and
// name, never by path. Should two processes of one data folder open the
// file, each read takes in what the other wrote (refresh), and each write
// merges with the file under a lock beside it, so neither loses the other's
// folders.
//
// Folders tidy themselves (his call, 2026-12-07): the person manages work,
// never machinery, so there is no route to remove one. Every job that names
// a folder stamps its use (Use). At each report the runner checks each folder
// (Tidy): one no longer there is marked missing, and leaves the file once it
// has been missing for MissingFor, so a disk unplugged for a weekend keeps
// its folders. List leaves out a folder not used for IdleAfter, but it stays
// in the file, since the file is also the wall's list of the person's
// folders (Paths). Only a missing folder ever leaves the file; registered
// again, it gets the same reference, which is its path's hash.
//
// It imports nothing of the module. Control packages never import it
// (cmd/agentbus/layers_test.go), and control, in agentbus up as in agentbus
// server, never opens the file: it knows a machine's folders from that
// machine's report (queue.Folders).
package folders

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

// MaxPath bounds a folder's path, in bytes.
const MaxPath = 4096

// ErrNotAbsolute: a folder is named by an absolute path.
var ErrNotAbsolute = errors.New("folders: the folder must be an absolute path, at most 4096 bytes")

// Why a typed folder cannot be used, one sentence each. None names the path:
// the refusal is stored on the control plane.
var (
	ErrNoFolder   = errors.New("the folder does not exist on the chosen machine")
	ErrNotDir     = errors.New("the folder is a file, not a directory")
	ErrUnreadable = errors.New("the folder cannot be read by the user the machine's runner runs as")
	ErrNoHome     = errors.New("the folder starts with ~, and the home folder of the user the machine's runner runs as is not known")
)

// Expand is path with a leading ~ or ~/ read as home, the home of the user
// this machine's runner runs as: a person types ~/project for a folder on
// that machine, and only that machine knows its home. Any other path comes
// back as it is, for CheckShape to judge; ~name (another user's home) is not
// expanded, so it stays a relative path and is refused there.
func Expand(path, home string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	if home == "" {
		return "", ErrNoHome
	}
	return filepath.Join(home, path[1:]), nil
}

// CheckShape says why path cannot name a folder by its shape alone, or nil:
// it must be an absolute path of at most MaxPath bytes. It touches no
// filesystem, so Register uses it to issue a reference without reading the
// folder; existence and readability are Check's, run on the folder's own
// machine through the folder job. The control plane cannot import this
// package, so it makes the same synchronous shape check inline
// (api/workspaces.go), letting ~ through for this machine's Expand.
func CheckShape(path string) error {
	if len(path) > MaxPath || !filepath.IsAbs(path) {
		return ErrNotAbsolute
	}
	return nil
}

// Check says why the folder at path cannot be used, or nil: it must be an
// absolute path to an existing directory this user can read.
func Check(path string) error {
	if err := CheckShape(path); err != nil {
		return err
	}
	fi, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return ErrNoFolder
	case err != nil:
		return ErrUnreadable
	case !fi.IsDir():
		return ErrNotDir
	}
	d, err := os.Open(path)
	if err != nil {
		return ErrUnreadable
	}
	defer d.Close()
	if _, err := d.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) {
		return ErrUnreadable
	}
	return nil
}

// Add checks the folder at path (Check), then registers it (Register): a
// folder a person typed, used from now on by its reference.
func (r *Registry) Add(path string) (string, error) {
	if err := Check(path); err != nil {
		return "", err
	}
	return r.Register(path)
}

// MissingFor is how long a folder is missing before it leaves the file, and
// IdleAfter how long a folder goes unused before List leaves it out.
const (
	MissingFor = 7 * 24 * time.Hour
	IdleAfter  = 30 * 24 * time.Hour
)

// Registry is the folders of one machine. It is safe for concurrent use.
type Registry struct {
	path string
	now  func() time.Time // SetClock

	mu      sync.Mutex
	machine string
	folders map[string]entry
	copies  []string // the folders that hold session copies (CopiesIn)
	seen    stamp    // the file as last read or written (refresh)
}

// stamp tells whether the file changed since it was last read.
type stamp struct {
	mod  time.Time
	size int64
}

type entry struct {
	Path string `json:"path"`
	// Used: when a job last named it, or it was last registered, at most
	// once a minute: the newest are reported first, and one unused for
	// IdleAfter is not reported.
	Used time.Time `json:"used"`
	// Missing: since when the folder has not been there, as Tidy found.
	Missing *time.Time `json:"missing,omitempty"`
}

type file struct {
	Machine string `json:"machine"`
	// compat 0.6: drop connector. Read a file a 0.5 runner wrote under the
	// old key; Open prefers Machine and save never writes this one.
	Connector string           `json:"connector,omitempty"`
	Folders   map[string]entry `json:"folders"`
}

// Open reads the registry at path, or makes one with a new machine id.
func Open(path string) (*Registry, error) {
	r := &Registry{path: path, now: time.Now, folders: map[string]entry{}}
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		var f file
		if json.Unmarshal(b, &f) != nil {
			return nil, errors.New("folders: " + filepath.Base(path) + " cannot be read")
		}
		id := f.Machine
		if id == "" {
			id = f.Connector // compat 0.6: drop connector (old key)
		}
		if !connectorShape(id) {
			return nil, errors.New("folders: " + filepath.Base(path) + " cannot be read")
		}
		r.machine = id
		for k, v := range f.Folders {
			r.folders[k] = v
		}
		r.seen = stampOf(path)
		return r, nil
	case !errors.Is(err, os.ErrNotExist):
		return nil, errors.New("folders: " + filepath.Base(path) + " cannot be read")
	}
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	r.machine = "con_" + hex.EncodeToString(raw[:])
	if err := r.update(func(map[string]entry) {}); err != nil {
		return nil, err
	}
	return r, nil
}

// Machine is this machine's id.
func (r *Registry) Machine() string { return r.machine }

// SetClock sets the clock the registry stamps uses and judges missing and
// idle folders by: tests move it (AGENTBUS_TEST_CLOCK_SKEW_MS across
// processes). Call it before the registry is shared.
func (r *Registry) SetClock(now func() time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = now
}

// Ref is the reference of the folder at path. It does not register it.
func Ref(path string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(path)))
	return "fld_" + hex.EncodeToString(sum[:8])
}

// Register keeps path and answers its reference. The folder need not exist
// yet: the turn that names it says so in its own words.
func (r *Registry) Register(path string) (string, error) {
	if err := CheckShape(path); err != nil {
		return "", err
	}
	path = filepath.Clean(path)
	ref := Ref(path)
	r.mu.Lock()
	defer r.mu.Unlock()
	_ = r.refresh()
	e, ok := r.folders[ref]
	now := r.now().UTC()
	// The time is written at most once a minute per folder: a busy session
	// does not rewrite the file on every turn.
	if ok && e.Path == path && fresh(e.Used, now) {
		return ref, nil
	}
	err := r.update(func(m map[string]entry) {
		// A folder still missing stays so: only Tidy, which looks, clears it.
		var missing *time.Time
		if old, ok := m[ref]; ok && old.Path == path {
			missing = old.Missing
		}
		m[ref] = entry{Path: path, Used: now, Missing: missing}
	})
	if err != nil {
		return "", err
	}
	return ref, nil
}

// fresh says used is less than a minute before now: a stamp that need not
// be written again.
func fresh(used, now time.Time) bool {
	d := now.Sub(used)
	return d >= 0 && d < time.Minute
}

// Use stamps each folder a job names as used now, at most once a minute
// per folder. A reference this machine does not hold is skipped.
func (r *Registry) Use(refs ...string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	_ = r.refresh()
	now := r.now().UTC()
	var stale []string
	for _, ref := range refs {
		if e, ok := r.folders[ref]; ok && !fresh(e.Used, now) {
			stale = append(stale, ref)
		}
	}
	if len(stale) == 0 {
		return nil
	}
	return r.update(func(m map[string]entry) {
		for _, ref := range stale {
			if e, ok := m[ref]; ok {
				e.Used = now
				m[ref] = e
			}
		}
	})
}

// Tidy checks that each folder is still there. One that is not is marked
// missing from now; one there again is no longer missing; one missing for
// MissingFor leaves the file, and so the wall's list (Paths), as it is no
// longer there to protect. A folder that cannot be read is not missing: only
// a path that is not there is. The runner calls it at each report.
func (r *Registry) Tidy() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.refresh(); err != nil {
		return err
	}
	now := r.now().UTC()
	gone := make(map[string]bool, len(r.folders))
	change := false
	for ref, e := range r.folders {
		g := notThere(e.Path)
		gone[ref] = g
		if g != (e.Missing != nil) || (g && now.Sub(*e.Missing) >= MissingFor) {
			change = true
		}
	}
	if !change {
		return nil
	}
	return r.update(func(m map[string]entry) {
		for ref, e := range m {
			g, looked := gone[ref]
			switch {
			case !looked:
				// Registered by another process since: the next report looks.
			case !g && e.Missing != nil:
				e.Missing = nil
				m[ref] = e
			case g && e.Missing == nil:
				t := now
				e.Missing = &t
				m[ref] = e
			case g && now.Sub(*e.Missing) >= MissingFor && notThere(e.Path):
				// Looked at again under the lock: a folder back by now stays.
				delete(m, ref)
			}
		}
	})
}

// notThere says nothing is at path, a part of it is not a folder, or what
// is there is not a folder (a file put in its place): the folder is
// missing. Any other failure to look is not proof it is gone.
func notThere(path string) bool {
	fi, err := os.Stat(path)
	if err == nil {
		return !fi.IsDir()
	}
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// Path is the folder a reference names, when this machine holds it.
func (r *Registry) Path(ref string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_ = r.refresh()
	e, ok := r.folders[ref]
	return e.Path, ok
}

// Within says the folder at path is the folder ref or inside it, once
// every symbolic link of both is resolved: a link inside the folder that
// leads out of it is not inside. False when ref is not this machine's.
func (r *Registry) Within(path, ref string) bool {
	dir, ok := r.Path(ref)
	if !ok || !filepath.IsAbs(path) {
		return false
	}
	return within(path, dir)
}

// WithinRef is Within for a folder named by its reference.
func (r *Registry) WithinRef(child, ref string) bool {
	p, ok := r.Path(child)
	return ok && r.Within(p, ref)
}

// WithinDir says the folder at path is dir or inside it, once every
// symbolic link of both is resolved.
func (r *Registry) WithinDir(path, dir string) bool {
	return filepath.IsAbs(path) && filepath.IsAbs(dir) && within(path, dir)
}

func within(folder, dir string) bool {
	f, err1 := filepath.EvalSymlinks(folder)
	d, err2 := filepath.EvalSymlinks(dir)
	if err1 != nil || err2 != nil {
		return false
	}
	return f == d || strings.HasPrefix(f, d+string(os.PathSeparator))
}

// CopiesIn names the folders that hold this machine's session copies: the
// data folder's sessions/ and worktrees/. List leaves out each folder inside
// them. A turn may still name one, such as the asked work of a session on a
// worktree, which runs in that session's copy, so it stays registered and a
// job that names it by reference still finds it. It is never one of the
// person's folders to pick.
func (r *Registry) CopiesIn(dirs ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.copies = r.copies[:0]
	for _, d := range dirs {
		r.copies = append(r.copies, filepath.Clean(d))
	}
}

// isCopy says path is inside one of dirs, or is a copy made by 0.2 in any
// data folder: worktrees/job_ and 16 hex digits, or a folder inside it.
// 0.3.0's migration registered those (a 0.2 asked turn named the asking
// job's copy), some in a data folder since moved, so its path is not known.
func isCopy(path string, dirs []string) bool {
	if inside(path, dirs) {
		return true
	}
	parts := strings.Split(path, string(os.PathSeparator))
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "worktrees" && oldJobID(parts[i+1]) {
			return true
		}
	}
	return false
}

// inside says path is inside one of dirs.
func inside(path string, dirs []string) bool {
	for _, d := range dirs {
		if strings.HasPrefix(path, d+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

// oldJobID says s is shaped as a job id: job_ and 16 lowercase hex digits.
func oldJobID(s string) bool {
	if len(s) != 20 || s[:4] != "job_" {
		return false
	}
	for _, c := range s[4:] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Folder is one folder as the control plane may know it.
type Folder struct {
	Ref     string
	Name    string    // the last part of its path
	Used    time.Time // when a job last named it (Use), or it was registered
	Missing bool      // Tidy found it not there
}

// List is the folders, last used first, at most max. Session copies are
// left out (CopiesIn), and so is a folder not used for IdleAfter, which
// stays in the file (Paths) all the same.
func (r *Registry) List(max int) []Folder {
	r.mu.Lock()
	_ = r.refresh()
	now := r.now().UTC()
	type kv struct {
		ref string
		e   entry
	}
	all := make([]kv, 0, len(r.folders))
	for k, v := range r.folders {
		if !isCopy(v.Path, r.copies) && now.Sub(v.Used) < IdleAfter {
			all = append(all, kv{k, v})
		}
	}
	r.mu.Unlock()
	sort.Slice(all, func(i, j int) bool {
		if !all[i].e.Used.Equal(all[j].e.Used) {
			return all[i].e.Used.After(all[j].e.Used)
		}
		return all[i].ref < all[j].ref
	})
	if len(all) > max {
		all = all[:max]
	}
	out := make([]Folder, len(all))
	for i, f := range all {
		name := filepath.Base(f.e.Path)
		if len(name) > MaxName {
			// JSON replaces a partial rune with U+FFFD, which can put
			// the reported name over the byte limit again.
			n := MaxName
			for n > 0 && !utf8.RuneStart(name[n]) {
				n--
			}
			name = name[:n]
		}
		out[i] = Folder{Ref: f.ref, Name: name, Used: f.e.Used, Missing: f.e.Missing != nil}
	}
	return out
}

// ErrUnread is why Paths has no list: the file could not be read, so a
// folder another process registered may be missing. Fixed wording.
var ErrUnread = errors.New("folders: the list of folders could not be read")

// Paths are the paths of every folder but those inside this machine's own
// copy folders (CopiesIn) by its real path: the person's own folders. They
// are for showing and tidying only: no wall reads them, since a walled turn
// writes only its own folders, wherever the person's are. A path is never
// left out by its name: a project
// under a folder named like a 0.2 copy (worktrees/job_...) is a project, and
// an old 0.2 copy still registered elsewhere counts as one too (found in
// review 2026-11-29, t_e8a630f24993fbbf). It
// reads the file again when another process changed it, and fails when that
// read fails, so a list missing a folder is never answered (found in review
// 2026-11-28).
func (r *Registry) Paths() ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.refresh(); err != nil {
		return nil, err
	}
	// By real paths, never by spelling: a registered path spelled inside a
	// copy folder that is a link to a project elsewhere is that project
	// (found in review 2026-11-29, t_8e7ced2f1ed6cddd).
	copies := make([]string, len(r.copies))
	for i, d := range r.copies {
		copies[i] = realPath(d)
	}
	var out []string
	for _, v := range r.folders {
		if !inside(realPath(v.Path), copies) {
			out = append(out, v.Path)
		}
	}
	sort.Strings(out)
	return out, nil
}

// realPath is p with its links resolved. Where p is not there, its deepest
// folder that is there is resolved, and the missing parts joined to it.
func realPath(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for d := p; ; {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			return filepath.Join(r, rest)
		}
		up := filepath.Dir(d)
		if up == d {
			return p
		}
		d, rest = up, filepath.Join(filepath.Base(d), rest)
	}
}

// update applies change to the folders as the file holds them now, under
// the lock beside it, and writes the result with mode 0600, by rename. The
// file is the one truth, so a folder another process registered is kept, and
// one Tidy removed stays removed. A file not there, or one that cannot be
// read, starts from the folders as this registry last knew them. The
// registry takes in what was written only once the write succeeded. r.mu is
// held, or the registry is not shared yet.
func (r *Registry) update(change func(map[string]entry)) error {
	unlock := lockFile(r.path + ".lock")
	defer unlock()
	m, found, err := r.read()
	if err != nil || !found {
		m = make(map[string]entry, len(r.folders))
		for k, v := range r.folders {
			m[k] = v
		}
	}
	change(m)
	b, _ := json.Marshal(file{Machine: r.machine, Folders: m})
	tmp := r.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return errors.New("folders: " + filepath.Base(r.path) + " could not be written")
	}
	if err := os.Rename(tmp, r.path); err != nil {
		return errors.New("folders: " + filepath.Base(r.path) + " could not be written")
	}
	r.folders = m
	r.seen = stampOf(r.path)
	return nil
}

// refresh takes in what another process wrote to the file since it was last
// read: the file's folders become the registry's. A file not there changes
// nothing. A read that fails leaves the file unseen, so the next refresh
// reads it again, and says so. r.mu is held.
func (r *Registry) refresh() error {
	if st := stampOf(r.path); st != r.seen {
		m, found, err := r.read()
		if err != nil {
			return err
		}
		if found {
			r.folders = m
		}
		r.seen = st
	}
	return nil
}

// read is the file's folders. found is false when it is not there; one that
// cannot be read or parsed is ErrUnread. The file's machine id is the
// registry's (Open).
func (r *Registry) read() (m map[string]entry, found bool, err error) {
	b, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, ErrUnread
	}
	var f file
	if json.Unmarshal(b, &f) != nil {
		return nil, false, ErrUnread
	}
	if f.Folders == nil {
		f.Folders = map[string]entry{}
	}
	return f.Folders, true, nil
}

func stampOf(path string) stamp {
	fi, err := os.Stat(path)
	if err != nil {
		return stamp{}
	}
	return stamp{fi.ModTime(), fi.Size()}
}

// lockFile holds an exclusive lock on path until the answer is called. A lock
// that cannot be taken is no lock: the write still goes, as before the file
// was shared.
func lockFile(path string) func() {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return func() {}
	}
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX) != nil {
		f.Close()
		return func() {}
	}
	// Released before the close: a child forked meanwhile holds a copy of
	// the file until it execs, and would keep the lock until then.
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }
}

func connectorShape(s string) bool {
	if len(s) != 20 || s[:4] != "con_" {
		return false
	}
	_, err := hex.DecodeString(s[4:])
	return err == nil
}
