package run

// Whether a file tool's call names a path outside its turn's folders, for the
// mark on it (event.ToolOutside). Nothing is refused.
//
// Inside are the folder the turn works in, a scratch as any other, and the
// turn's own temp folder, which goes with the turn. A review keeps its
// session scratch alongside its checkout. The agent's own home is
// outside: what is written there (its notes, its config) stays, and changes the
// agent's later turns, so it is worth seeing.
//
// A path is walked from / one name at a time, as the system finds it, and a
// folder is known by its identity (os.SameFile), never by its spelling: so
// /tmp and /private/tmp, another case on macOS and a link in are all the same
// folder. The walk only asks what a name is and where a link leads. It opens
// nothing, so a pipe or a device cannot hold it. Two places it never looks into,
// and there the rest of the path stands as written: another user's folder, and a
// mount of another machine or program, which may never answer. A folder the
// turn's own is in is neither.

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/harness"
)

// turnFiles is what decides one running turn's marks.
type turnFiles struct {
	tools        harness.FileTools
	folder, home string
	dirs         []os.FileInfo // the turn's folders
	way          []os.FileInfo // every folder above one of them
	real         []string      // their real paths
	// mounts lists where other machines' and programs' file systems are
	// mounted (farMounts), read without asking any of them.
	mounts func() ([]string, error)
	uid    uint32 // the runner's user
	system uint32 // the owner of /: the system's own folders
}

// newTurnFiles reads the turn's folders, once, as it starts. Nil, which marks
// nothing, for a harness with no file tools and for a folder that cannot be read.
func newTurnFiles(tools harness.FileTools, folder, temp, home, reviewScratch string) *turnFiles {
	root, err := os.Stat("/")
	if len(tools.Tools) == 0 || !filepath.IsAbs(folder) || err != nil {
		return nil
	}
	f := &turnFiles{tools: tools, folder: filepath.Clean(folder), home: home, mounts: farMounts, uid: uint32(os.Geteuid()), system: uidOf(root)}
	for _, d := range []string{folder, temp, reviewScratch} {
		if d == "" {
			continue
		}
		real, err := filepath.EvalSymlinks(d)
		if err != nil {
			return nil
		}
		fi, err := os.Stat(real)
		if err != nil {
			return nil
		}
		f.dirs, f.real = append(f.dirs, fi), append(f.real, real)
		for up := filepath.Dir(real); ; up = filepath.Dir(up) {
			if fi, err := os.Stat(up); err == nil {
				f.way = append(f.way, fi)
			}
			if up == filepath.Dir(up) {
				break
			}
		}
	}
	return f
}

// outside says one of paths, as a file tool's call names them, is outside the
// turn's folders. One that cannot be read says nothing. known: a relative path
// is the turn's own agent's.
func (f *turnFiles) outside(paths []string, known bool) bool {
	far, err := f.mounts()
	if err != nil {
		return false
	}
	for _, p := range paths {
		if abs, ok := f.absolute(p, known); ok {
			if in, ok := f.holds(abs, far); ok && !in {
				return true
			}
		}
	}
	return false
}

// maxPathLen bounds a path that is read: Linux's PATH_MAX.
const maxPathLen = 4096

// absolute is p as its harness reads it, absolute and clean: every one of them
// takes .. off as text, before the system sees the path. False when it cannot be
// read.
func (f *turnFiles) absolute(p string, known bool) (string, bool) {
	if p == "" || len(p) > maxPathLen || strings.ContainsRune(p, 0) {
		return "", false
	}
	if f.tools.FileURL && strings.HasPrefix(p, "file:") {
		u, err := url.Parse(p)
		if err != nil || u.Host != "" || !filepath.IsAbs(u.Path) {
			return "", false
		}
		return filepath.Clean(u.Path), true
	}
	if f.tools.Home && strings.HasPrefix(p, "~") {
		if p != "~" && p[1] != '/' || !filepath.IsAbs(f.home) {
			return "", false // another user's home, or none known
		}
		return filepath.Join(f.home, p[1:]), true
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p), true
	}
	if !f.tools.Relative || !known {
		return "", false
	}
	return filepath.Join(f.folder, p), true
}

// maxLinks is how many links one path may lead through, as the system's own
// limit (macOS 32, Linux 40).
const maxLinks = 40

// holds says path, absolute and clean, is one of the turn's folders or in one.
// ok is false when its links lead in a circle.
func (f *turnFiles) holds(path string, far []string) (in, ok bool) {
	type place struct {
		path string
		in   bool // one of the turn's folders, or in one
		look bool // a folder the walk may look into
	}
	at := []place{{path: "/", in: f.is(f.dirs, "/"), look: true}}
	rest := strings.Split(path, "/")
	for links := 0; len(rest) > 0; {
		name := rest[0]
		rest = rest[1:]
		switch name {
		case "", ".":
			continue
		case "..": // of a link's target only
			if len(at) > 1 {
				at = at[:len(at)-1]
			}
			continue
		}
		from := at[len(at)-1]
		next := place{path: filepath.Join(from.path, name), in: from.in}
		if from.look && !f.isFar(next.path, far) {
			if fi, err := os.Lstat(next.path); err == nil {
				switch {
				case fi.Mode()&os.ModeSymlink != 0:
					to, err := os.Readlink(next.path)
					if links++; err != nil || links > maxLinks {
						return false, false
					}
					if filepath.IsAbs(to) {
						at = at[:1]
					}
					rest = append(strings.Split(to, "/"), rest...)
					continue
				case fi.IsDir():
					next.in = from.in || isOne(f.dirs, fi)
					o := uidOf(fi)
					next.look = o == f.uid || o == f.system || isOne(f.way, fi) || isOne(f.dirs, fi)
				}
			}
		}
		at = append(at, next)
	}
	return at[len(at)-1].in, true
}

func (f *turnFiles) is(list []os.FileInfo, dir string) bool {
	fi, err := os.Stat(dir)
	return err == nil && isOne(list, fi)
}

// isFar says a file system of far is mounted at path, and none of the turn's
// folders is on it. Case is not compared: a wrong yes only leaves a path as
// written.
func (f *turnFiles) isFar(path string, far []string) bool {
	for _, m := range far {
		if !strings.EqualFold(m, path) {
			continue
		}
		for _, r := range f.real {
			if r == m || strings.HasPrefix(r, strings.TrimSuffix(m, "/")+"/") {
				return false
			}
		}
		return true
	}
	return false
}

func isOne(list []os.FileInfo, fi os.FileInfo) bool {
	for _, d := range list {
		if os.SameFile(d, fi) {
			return true
		}
	}
	return false
}

func uidOf(fi os.FileInfo) uint32 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Uid
	}
	return ^uint32(0)
}

// setFiles records a running turn's file tools and folders.
func (t *replacements) setFiles(session, turn string, f *turnFiles) {
	if f == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.files == nil {
		t.files = map[turnKey]*turnFiles{}
	}
	t.files[turnKey{session, turn}] = f
}

// FileCalls are a running turn's file tools, for the gateway's mark
// (gateway.SetFiles). A turn not running, or of a harness with none, gets a zero
// one.
func (e *Engine) FileCalls(session, turn string) gateway.FileCalls {
	e.replaced.mu.Lock()
	defer e.replaced.mu.Unlock()
	f := e.replaced.files[turnKey{session, turn}]
	if f == nil {
		return gateway.FileCalls{}
	}
	return gateway.FileCalls{Tools: f.tools, Outside: f.outside}
}
