package gitmirror

// The mirrors' folder, and every file this package touches: all through one
// os.Root on control's mirrors folder, which the command opens and hands in
// (New), with go-billy built on it (osfs.FromRoot) for go-git's storage.
// Nothing here opens a path of its own: a name that leaves the root is
// refused by the root.
//
// In the folder:
//
//	<key>/                    a mirror, such as github/o/r.git: a bare repository
//	.staging/<random>/        a push's staging store, or a first fetch's
//	.forgotten-<random>/      mirrors of a removed prefix, on their way out
//
// No key starts with a dot (keyOK), so none is a staging folder.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/helper/chroot"
	"github.com/go-git/go-billy/v6/osfs"
	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/cache"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/plumbing/protocol/packp"
	"github.com/go-git/go-git/v6/storage"
	"github.com/go-git/go-git/v6/storage/filesystem"
)

const stagingDir = ".staging"

// Mirrors are the mirrors under one folder, control's own.
type Mirrors struct {
	fs    *osfs.RootOS
	limit int           // mirrors per prefix (MaxPerPrefix)
	slots chan struct{} // places for operations at once (MaxAtOnce)
	// waiting is how many requests wait for a place now.
	waiting atomic.Int32

	mu       sync.Mutex
	locks    map[string]*keyLock // one per mirror in use; gone when none uses it
	prefixes map[string]*prefix  // one per integration
	heldCap  int                 // pushes per prefix waiting for Decide (MaxHeldPerPrefix)

	// In this package's tests only, set under mu: wrap the storage go-git
	// serves from, to fail it.
	testServe, testStage func(storage.Storer) storage.Storer
	testBeforeHead       func() // between a fetch's pack and its HEAD
}

// prefix is one integration's: its lock covers making a mirror under it
// (the count and the move into place), removing one, and Forget. gen is
// raised by Forget, so a first fetch that began before it never moves in.
type prefix struct {
	mu   sync.Mutex
	gen  uint64
	held int
}

type keyLock struct {
	mu    sync.Mutex
	users int
}

// New are the mirrors in root, an os.Root on control's mirrors folder: a
// mirror is made by its first fetch that works. What a stop cut short is
// removed: staging stores (a push's objects that never landed, a first
// fetch's) and forgotten mirrors.
func New(root *os.Root) (*Mirrors, error) {
	f, err := osfs.FromRoot(root)
	if err != nil {
		return nil, err
	}
	m := &Mirrors{fs: f, limit: MaxPerPrefix, heldCap: MaxHeldPerPrefix, slots: make(chan struct{}, MaxAtOnce), locks: map[string]*keyLock{}, prefixes: map[string]*prefix{}}
	es, err := f.ReadDir(".")
	if err != nil {
		return nil, err
	}
	for _, e := range es {
		if e.Name() == stagingDir || strings.HasPrefix(e.Name(), ".forgotten-") {
			if err := f.RemoveAll(e.Name()); err != nil {
				return nil, err
			}
		}
	}
	return m, nil
}

// slot is one place of MaxAtOnce, held by one request.
type slot struct {
	m    *Mirrors
	held bool
}

// admit waits for a place, until ctx ends.
func (m *Mirrors) admit(ctx context.Context) (*slot, bool) {
	s := &slot{m: m}
	return s, s.again(ctx)
}

func (s *slot) again(ctx context.Context) bool {
	if s.held {
		return true
	}
	select {
	case s.m.slots <- struct{}{}:
		s.held = true
		return true
	default:
	}
	s.m.waiting.Add(1)
	defer s.m.waiting.Add(-1)
	select {
	case s.m.slots <- struct{}{}:
		s.held = true
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *slot) release() {
	if s.held {
		s.held = false
		<-s.m.slots
	}
}

// locked runs f under the mirror's lock: what moves the mirror's refs, and
// what makes or removes it. The lock's entry goes once no request uses it.
func (m *Mirrors) locked(key string, f func()) {
	m.mu.Lock()
	l := m.locks[key]
	if l == nil {
		l = &keyLock{}
		m.locks[key] = l
	}
	l.users++
	m.mu.Unlock()
	l.mu.Lock()
	defer func() {
		l.mu.Unlock()
		m.mu.Lock()
		if l.users--; l.users == 0 {
			delete(m.locks, key)
		}
		m.mu.Unlock()
	}()
	f()
}

// prefixOf is the state of key's integration, its first part.
func (m *Mirrors) prefixOf(key string) *prefix {
	name, _, _ := strings.Cut(key, "/")
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.prefixes[name]
	if p == nil {
		p = &prefix{}
		m.prefixes[name] = p
	}
	return p
}

// hold counts a push of key's integration waiting for Decide: false when
// as many wait as it holds.
func (m *Mirrors) hold(key string) bool {
	p := m.prefixOf(key)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.held >= m.heldCap {
		return false
	}
	p.held++
	return true
}

func (m *Mirrors) unhold(key string) {
	p := m.prefixOf(key)
	p.mu.Lock()
	p.held--
	p.mu.Unlock()
}

func (m *Mirrors) exists(key string) bool {
	fi, err := m.fs.Stat(path.Join(key, "HEAD"))
	return err == nil && !fi.IsDir()
}

// storage is go-git's storage of the folder dir, under the root, with
// alternates resolved under the root too.
func (m *Mirrors) storage(dir string) (*filesystem.Storage, error) {
	sub, err := m.fs.Chroot(dir)
	if err != nil {
		return nil, err
	}
	return filesystem.NewStorageWithOptions(sub, cache.NewObjectLRUDefault(), filesystem.Options{AlternatesFS: m.fs}), nil
}

func (m *Mirrors) wrap(st storage.Storer) storage.Storer {
	m.mu.Lock()
	f := m.testServe
	m.mu.Unlock()
	if f != nil {
		return f(st)
	}
	return st
}

func (m *Mirrors) wrapStaging(st storage.Storer) storage.Storer {
	m.mu.Lock()
	f := m.testStage
	m.mu.Unlock()
	if f != nil {
		return f(st)
	}
	return st
}

func random() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// fresh makes an empty bare repository in a staging folder of its own.
func (m *Mirrors) fresh() (string, *filesystem.Storage, error) {
	dir := path.Join(stagingDir, random())
	if err := m.fs.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	st, err := m.storage(dir)
	if err == nil {
		if _, err = git.Init(st); err != nil {
			st = nil // Init closed it
		}
	}
	if err != nil {
		_ = m.fs.RemoveAll(dir)
		return "", nil, err
	}
	return dir, st, nil
}

// count is how many mirrors the prefix of key keeps.
func (m *Mirrors) count(key string) int {
	prefix, _, _ := strings.Cut(key, "/")
	owners, _ := m.fs.ReadDir(prefix)
	n := 0
	for _, o := range owners {
		repos, _ := m.fs.ReadDir(path.Join(prefix, o.Name()))
		for _, r := range repos {
			if r.IsDir() && strings.HasSuffix(r.Name(), ".git") {
				n++
			}
		}
	}
	return n
}

// make fetches the remote into a staging folder and, once that worked,
// moves it in as the mirror of key: a fetch that fails leaves no folder.
// Under the mirror's lock; the count and the move into place under the
// integration's too, so mirrors made at once never pass the limit, and one
// whose integration was forgotten meanwhile never moves in.
func (m *Mirrors) make(ctx context.Context, r Remote, gen uint64) error {
	p := m.prefixOf(r.Key)
	p.mu.Lock()
	full, gone := m.count(r.Key) >= m.limit, p.gen != gen
	p.mu.Unlock()
	switch {
	case gone:
		return errGone
	case full:
		return errFull
	}
	dir, st, err := m.fresh()
	if err != nil {
		return err
	}
	defer m.fs.RemoveAll(dir) // gone once moved in, and when not
	err = m.fetch(ctx, st, r)
	_ = st.Close()
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.gen != gen:
		return errGone
	case m.count(r.Key) >= m.limit:
		return errFull
	}
	if err := m.fs.Rename(dir, r.Key); err != nil {
		m.tidy(r.Key)
		return err
	}
	return nil
}

var (
	errFull = errors.New("gitmirror: full")
	errGone = errors.New("gitmirror: forgotten")
)

// tidy removes the empty parent folders a key's mirror left, up to its
// prefix's. Under the integration's lock.
func (m *Mirrors) tidy(key string) {
	for d := path.Dir(key); d != "." && d != "/"; d = path.Dir(d) {
		if es, err := m.fs.ReadDir(d); err != nil || len(es) > 0 || m.fs.Remove(d) != nil {
			return
		}
	}
}

// drop removes the mirror of key: what was fetched with a credential that
// no longer reads it. Under the mirror's lock.
func (m *Mirrors) drop(key string) {
	p := m.prefixOf(key)
	p.mu.Lock()
	defer p.mu.Unlock()
	aside := ".forgotten-" + random()
	if m.fs.Rename(key, aside) == nil {
		_ = m.fs.RemoveAll(aside)
		m.tidy(key)
	}
}

// Forget removes every mirror under prefix, an integration's name: what
// it fetched with a credential goes with the credential. Under the
// integration's lock, so a first fetch under way never moves in after it.
// It does not wait for a request under way, such as a push held for a
// person: the mirrors are moved aside at once, so such a request finds no
// mirror, and are removed.
func (m *Mirrors) Forget(name string) error {
	if !keyOK(name) || strings.Contains(name, "/") {
		return errors.New("gitmirror: not an integration's name")
	}
	p := m.prefixOf(name)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gen++
	aside := ".forgotten-" + random()
	if err := m.fs.Rename(name, aside); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return m.fs.RemoveAll(aside)
}

// staging is one push's store: an empty bare repository whose alternates
// name the mirror's objects, as git's own receive-pack quarantine does, so
// a thin pack resolves against the mirror and the rules read the mirror's
// history, while no other request can read what the push brought.
type staging struct {
	m   *Mirrors
	dir string
	st  *filesystem.Storage
}

// stage makes the staging store of a push to key's mirror.
func (m *Mirrors) stage(key string) (*staging, error) {
	if !m.exists(key) {
		return nil, errors.New("gitmirror: no mirror")
	}
	dir, st, err := m.fresh()
	if err != nil {
		return nil, err
	}
	s := &staging{m: m, dir: dir, st: st}
	f, err := m.fs.Create(path.Join(dir, "objects", "info", "alternates"))
	if err == nil {
		_, err = f.Write([]byte("/" + key + "/objects\n"))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		s.drop()
		return nil, err
	}
	return s, nil
}

// close closes the staging store's storage, and lets its caches go: what
// is left is its folder on disk.
func (s *staging) close() {
	if s.st != nil {
		_ = s.st.Close()
		s.st = nil
	}
}

// open opens the staging store's storage again.
func (s *staging) open() error {
	if s.st != nil {
		return nil
	}
	st, err := s.m.storage(s.dir)
	if err != nil {
		return err
	}
	s.st = st
	return nil
}

// drop removes the staging store, and with it everything the push
// brought: none of it enters the mirror.
func (s *staging) drop() {
	s.close()
	_ = s.m.fs.RemoveAll(s.dir)
}

// checkMove says why c may not move key's mirror, or "": the commit is in
// the push, the branch is where the mirror has it (absent for a create),
// and an update is a fast-forward of it in the mirror's history.
func (m *Mirrors) checkMove(stage *staging, key string, gen uint64, c *packp.Command) string {
	head, err := object.GetCommit(stage.st, c.New)
	if err != nil {
		return whyNoCommit
	}
	mst, err := m.mirror(key, gen)
	if err != nil {
		return whyMirror
	}
	defer mst.Close()
	cur, err := mst.Reference(c.Name)
	switch {
	case c.Action() == packp.Create:
		if err == nil {
			return whyStale
		}
		if !errors.Is(err, plumbing.ErrReferenceNotFound) {
			return whyMirror
		}
		return ""
	case err != nil || cur.Hash() != c.Old:
		return whyStale
	}
	old, err := object.GetCommit(stage.st, c.Old)
	if err != nil {
		return whyStale
	}
	if ok, err := old.IsAncestor(head); err != nil || !ok {
		return whyNotFF
	}
	return ""
}

// genOf is the generation of key's integration now: what a request
// starts with, and what each of its writes to the mirror is checked
// against.
func (m *Mirrors) genOf(key string) uint64 {
	p := m.prefixOf(key)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.gen
}

// mirror is go-git's storage of key's mirror, for a request that started
// at gen. Every write through it (a fetch's pack, a ref, HEAD, a folder)
// holds the integration's lock and is refused once Forget raised the
// generation: checked before the write, since go-billy makes a missing
// parent folder as it writes, so a write after Forget would make the
// mirror's path again.
func (m *Mirrors) mirror(key string, gen uint64) (*filesystem.Storage, error) {
	g := &guarded{fs: m.fs, p: m.prefixOf(key), gen: gen}
	if !m.exists(key) {
		return nil, errors.New("gitmirror: no mirror")
	}
	return filesystem.NewStorageWithOptions(chroot.New(g, key), cache.NewObjectLRUDefault(), filesystem.Options{AlternatesFS: m.fs}), nil
}

// guarded is the mirrors' root, its writes under the integration's lock
// and its generation.
type guarded struct {
	fs  *osfs.RootOS
	p   *prefix
	gen uint64
}

func (g *guarded) write(f func() error) error {
	g.p.mu.Lock()
	defer g.p.mu.Unlock()
	if g.p.gen != g.gen {
		return errGone
	}
	return f()
}

func (g *guarded) Create(name string) (billy.File, error) {
	return g.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o666)
}

func (g *guarded) Open(name string) (billy.File, error) { return g.fs.Open(name) }

func (g *guarded) OpenFile(name string, flag int, perm fs.FileMode) (billy.File, error) {
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) == 0 {
		return g.fs.OpenFile(name, flag, perm)
	}
	var f billy.File
	err := g.write(func() (err error) { f, err = g.fs.OpenFile(name, flag, perm); return err })
	return f, err
}

func (g *guarded) Stat(name string) (fs.FileInfo, error) { return g.fs.Stat(name) }

func (g *guarded) Rename(from, to string) error {
	return g.write(func() error { return g.fs.Rename(from, to) })
}

func (g *guarded) Remove(name string) error {
	return g.write(func() error { return g.fs.Remove(name) })
}

func (g *guarded) Join(elem ...string) string { return g.fs.Join(elem...) }

func (g *guarded) TempFile(dir, prefix string) (billy.File, error) {
	var f billy.File
	err := g.write(func() (err error) { f, err = g.fs.TempFile(dir, prefix); return err })
	return f, err
}

func (g *guarded) ReadDir(name string) ([]fs.DirEntry, error) { return g.fs.ReadDir(name) }

func (g *guarded) MkdirAll(name string, perm fs.FileMode) error {
	return g.write(func() error { return g.fs.MkdirAll(name, perm) })
}

func (g *guarded) Lstat(name string) (fs.FileInfo, error) { return g.fs.Lstat(name) }

func (g *guarded) Symlink(target, link string) error {
	return g.write(func() error { return g.fs.Symlink(target, link) })
}

func (g *guarded) Readlink(name string) (string, error) { return g.fs.Readlink(name) }

func (g *guarded) Chroot(p string) (billy.Filesystem, error) { return chroot.New(g, p), nil }

func (g *guarded) Root() string { return g.fs.Root() }

func (g *guarded) Capabilities() billy.Capability { return billy.Capabilities(g.fs) }
