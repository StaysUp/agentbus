package isolation

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Which files of a tree are the work is git's answer, asked again at every
// checkpoint and on both sides of an update, of the repo that owns each path,
// as git itself answers it. AgentBus keeps no list of its own between two
// checkpoints: only the record, from which a file leaves when the disk no
// longer has it (stageTree), as git never ignores a file its index holds.
//
//   - A path belongs to the deepest repo above it: a folder holding a .git
//     (the folder's own, a nested repo, a submodule), or a folder's top. A
//     top with no .git of its own inside a repo takes that repo's word, as
//     git does when it runs there (enclosing.go). Its
//     git folder is found as git finds it: a .git folder, or a .git file
//     read relative to where it sits (a submodule's "gitdir: ../.git/modules/x").
//     A folder whose .git is a file (a worktree, a submodule opened as the
//     folder) has it read at Open into the copy's state (saveFolderGit), since
//     the copy holds no .git there for an agent's git to write through. So
//     does every repo below the top, whose .git the copy never holds
//     (nestedgit.go): its folder is a repo by what was kept.
//   - That repo's index says what it tracks: each such file is the work,
//     whatever any rule says, under the name the disk lists it by (spelled).
//   - Its rules say what else is left out, and only its: its .gitignore files,
//     its info/exclude, its core.excludesFile (relative to its work tree's top,
//     as git reads it), else the user's; a parent repo's rules never reach
//     into a nested one, as git status there does not read them. A folder's
//     top also gets the built-in list (gitBuiltinIgnore), less each rule git
//     matches to a file the repo tracks; a top inside a repo does not.
//
// Every question goes to git through a scratch git folder of the repo's object
// format, which reads the repo's index and rule files only: none of the
// person's config, hooks or programs runs, and names compare as the private
// repo's probe of the disk found (core.ignorecase, core.precomposeunicode).

// treeRules is what a walk asks of a tree (walkTree): for each folder it
// lists, the files the repo there tracks, if one is; and which of a batch of
// paths the owning repos' rules leave out.
type treeRules interface {
	// kept says whether dir is a repo by rules kept for it, with no .git
	// there: a walk takes it as a folder holding a .git.
	kept(dir string) bool
	repo(ctx context.Context, dir string, hasGit bool) (map[string]bool, error)
	ignored(ctx context.Context, paths []string) (map[string]bool, error)
}

// metaReadHook, when non-nil (tests only), runs with the resolved path just
// before reading a tree-owned metadata file in a copy.
var metaReadHook func(path string)

// gitWork answers treeRules for the tree root, by git.
type gitWork struct {
	s      *Space
	root   string
	copyRt *copyRoot               // confined handle to root for copy walks (saved != nil)
	tops   map[string]bool         // folders that are a folder's top ("" for root)
	saved  func(dir string) string // the git folder kept for a top or a nested repo, or ""
	tmp    string
	fold   []string
	glob   string // the user's excludes file, or "" for none
	n      int
	regs   map[string][]string // a repo's folder: its check-ignore git arguments
	// up is the repo above a top that holds no .git, or none (enclosing.go);
	// frames, a top's work tree for its rules when it has one.
	up     func(dir string) (*enclosing, error)
	frames map[string]*frame
}

// copyRoot confines tree-owned git metadata reads to a copy's root directory
// through an open os.Root handle, eliminating check-then-read races.
type copyRoot struct {
	fd   *os.Root
	dir  string
	eval string
}

var (
	errOutsideCopy = errors.New("isolation: path escapes copy")
	errNotRegular  = errors.New("isolation: not a regular file")
)

func openCopyRoot(dir string) (*copyRoot, error) {
	fd, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	r := &copyRoot{fd: fd, dir: filepath.Clean(dir)}
	if ev, err := filepath.EvalSymlinks(dir); err == nil {
		r.eval = ev
	}
	return r, nil
}

func (r *copyRoot) close() {
	if r != nil && r.fd != nil {
		r.fd.Close()
	}
}

// rel maps p to a path local to r's root without collapsing ".." before
// symlinks, checking both the root path and its symlink-resolved path
// (e.g. /var vs /private/var on macOS).
func (r *copyRoot) rel(p string) (string, bool) {
	for _, base := range []string{r.dir, r.eval} {
		if base == "" {
			continue
		}
		if p == base {
			return ".", true
		}
		prefix := base
		if !strings.HasSuffix(prefix, string(filepath.Separator)) {
			prefix += string(filepath.Separator)
		}
		if rest, ok := strings.CutPrefix(p, prefix); ok {
			rest = strings.TrimLeft(rest, string(filepath.Separator))
			if rest == "" {
				return ".", true
			}
			return rest, true
		}
	}
	return "", false
}

// openRaw opens p strictly within r's root handle without blocking on FIFOs
// and returns the open descriptor along with its fstat info.
func (r *copyRoot) openRaw(p string) (*os.File, fs.FileInfo, error) {
	rel, ok := r.rel(p)
	if !ok {
		return nil, nil, errOutsideCopy
	}
	if metaReadHook != nil {
		metaReadHook(p)
	}
	const flags = os.O_RDONLY | syscall.O_NONBLOCK
	f, err := r.fd.OpenFile(rel, flags, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
			return nil, nil, err
		}
		// os.Root rejects absolute symlinks even when their target stays inside the
		// root. Walk components inside r.fd, rewriting any in-root absolute symlink
		// to its root-relative target, and open the resolved path through r.fd.
		resolved, rerr := r.resolveAbsLinks(rel)
		if rerr != nil {
			return nil, nil, rerr
		}
		f, err = r.fd.OpenFile(resolved, flags, 0)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
				return nil, nil, err
			}
			return nil, nil, errOutsideCopy
		}
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, fi, nil
}

// open opens p strictly within r's root handle and requires a regular file.
func (r *copyRoot) open(p string) (*os.File, error) {
	f, fi, err := r.openRaw(p)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		return nil, errNotRegular
	}
	return f, nil
}

func (r *copyRoot) resolveAbsLinks(rel string) (string, error) {
	const maxLinks = 40
	parts := strings.Split(filepath.ToSlash(rel), "/")
	cur := "."
	links := 0
	for i := 0; i < len(parts); i++ {
		p := parts[i]
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			if cur == "." {
				return "", errOutsideCopy
			}
			if idx := strings.LastIndexByte(cur, '/'); idx >= 0 {
				cur = cur[:idx]
			} else {
				cur = "."
			}
			continue
		}
		next := p
		if cur != "." {
			next = cur + "/" + p
		}
		fi, err := r.fd.Lstat(next)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
				return "", err
			}
			return "", errOutsideCopy
		}
		if fi.Mode()&fs.ModeSymlink == 0 {
			if i+1 < len(parts) && !fi.IsDir() {
				return "", errNotRegular
			}
			cur = next
			continue
		}
		links++
		if links > maxLinks {
			return "", errOutsideCopy
		}
		target, err := r.fd.Readlink(next)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
				return "", err
			}
			return "", errOutsideCopy
		}
		var nextRel string
		if filepath.IsAbs(target) {
			var ok bool
			nextRel, ok = r.rel(target)
			if !ok {
				return "", errOutsideCopy
			}
			cur = "."
		} else {
			nextRel = target
		}
		rest := parts[i+1:]
		tparts := strings.Split(filepath.ToSlash(nextRel), "/")
		parts = append(tparts, rest...)
		i = -1
	}
	return cur, nil
}

func (r *copyRoot) readFile(p string) ([]byte, error) {
	f, err := r.open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func (r *copyRoot) copyRegular(src, dst string) error {
	f, err := r.open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, cerr := io.Copy(out, f)
	if werr := out.Close(); cerr == nil {
		cerr = werr
	}
	return cerr
}

func (r *copyRoot) isDir(p string) bool {
	f, fi, err := r.openRaw(p)
	if err != nil {
		return false
	}
	f.Close()
	return fi.IsDir()
}

func (r *copyRoot) readDirNames(dir string) ([]string, error) {
	f, fi, err := r.openRaw(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if !fi.IsDir() {
		return nil, errNotRegular
	}
	return f.Readdirnames(-1)
}

func (r *copyRoot) gitDirOf(work string) string {
	p := filepath.Join(work, ".git")
	rel, ok := r.rel(p)
	if !ok {
		return ""
	}
	fi, err := r.fd.Lstat(rel)
	if err != nil {
		return ""
	}
	if fi.IsDir() {
		return p
	}
	if !fi.Mode().IsRegular() {
		return ""
	}
	b, err := r.readFile(p)
	if err != nil {
		return ""
	}
	g, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
	if !ok {
		return ""
	}
	g = strings.TrimSpace(g)
	if !filepath.IsAbs(g) {
		g = filepath.Join(work, g)
	}
	g = filepath.Clean(g)
	if !r.isDir(g) {
		return ""
	}
	return g
}

func (r *copyRoot) commonDir(gitdir string) string {
	b, err := r.readFile(filepath.Join(gitdir, "commondir"))
	if err != nil {
		return gitdir
	}
	p := strings.TrimSpace(string(b))
	if !filepath.IsAbs(p) {
		p = filepath.Join(gitdir, p)
	}
	p = filepath.Clean(p)
	if !r.isDir(p) {
		return gitdir
	}
	return p
}

// newWork is the rules of the tree root, whose folders' tops are tops; saved,
// when not nil, finds the git folder kept for a top or a nested repo at Open.
// close removes its scratch folders.
func (s *Space) newWork(ctx context.Context, root string, tops []string, saved func(string) string) (*gitWork, error) {
	if err := os.MkdirAll(s.state(), 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(s.state(), ".work-")
	if err != nil {
		return nil, err
	}
	w := &gitWork{s: s, root: root, tops: map[string]bool{}, saved: saved, tmp: tmp, regs: map[string][]string{}, frames: map[string]*frame{}}
	if saved == nil {
		// The person's folder: the repo above a top is found there now.
		w.up = func(dir string) (*enclosing, error) {
			return findEnclosing(filepath.Join(root, filepath.FromSlash(dir)))
		}
	} else {
		cr, err := openCopyRoot(root)
		if err != nil {
			os.RemoveAll(tmp)
			return nil, err
		}
		w.copyRt = cr
	}
	for _, t := range tops {
		w.tops[t] = true
	}
	for _, k := range []string{"core.ignorecase", "core.precomposeunicode"} {
		if out, _, code, _ := s.runGit(ctx, "config", "--get", k); code == 0 {
			w.fold = append(w.fold, "-c", k+"="+strings.TrimSpace(string(out)))
		}
	}
	w.glob = s.globalExcludes(ctx)
	return w, nil
}

func (w *gitWork) close() {
	w.copyRt.close()
	os.RemoveAll(w.tmp)
}

// copyWork is the rules of the copy itself.
func (s *Space) copyWork(ctx context.Context) (*gitWork, error) {
	tops := []string{""}
	if len(s.Folders) > 0 {
		tops = tops[:0]
		for _, f := range s.Folders {
			tops = append(tops, f.Name)
		}
	}
	isTop := map[string]bool{}
	for _, t := range tops {
		isTop[t] = true
	}
	// The repos below the top whose rules were kept, by their folder's name
	// in the state (nestedGitDir): one listing, so the walk asks no disk per
	// folder.
	kept := map[string]bool{}
	des, err := os.ReadDir(filepath.Join(s.state(), "folder-git", "in"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		// Unread, a kept repo's rules would be skipped and its ignored
		// files taken as the work.
		return nil, errNotRead
	}
	for _, de := range des {
		kept[de.Name()] = de.IsDir()
	}
	w, err := s.newWork(ctx, s.Dir, tops, func(dir string) string {
		if !isTop[dir] {
			if d := s.nestedGitDir(dir); kept[filepath.Base(d)] {
				return d
			}
			return ""
		}
		d := s.folderGitDir(dir)
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			return d
		}
		return ""
	})
	if err != nil {
		return nil, err
	}
	// The repo above a top, as kept at Open or by the update nearest on
	// the copy's line (upRoot); never looked for above the copy, which is no
	// folder of the person's.
	root, err := s.upRoot(ctx)
	if err != nil {
		w.close()
		return nil, err
	}
	w.up = func(dir string) (*enclosing, error) {
		if !isTop[dir] {
			return nil, nil
		}
		return savedEnclosing(upDirIn(root, dir))
	}
	return w, nil
}

// errIndex: a repo's index is there but git could not read it, so what the
// repo tracks is not known; nothing is recorded rather than its files left out.
var errIndex = errors.New("isolation: a git repository's index could not be read, so its files were not recorded")

func (w *gitWork) kept(dir string) bool {
	return w.saved != nil && w.saved(dir) != ""
}

func (w *gitWork) repo(ctx context.Context, dir string, hasGit bool) (map[string]bool, error) {
	top := w.tops[dir]
	if !top && !hasGit && !w.kept(dir) {
		return nil, nil
	}
	if _, ok := w.regs[dir]; ok {
		return nil, nil
	}
	// A top inside a repo takes that repo's word (enclosing.go). In the copy
	// it is kept at Open, so a .git a turn makes at the top does not stand in
	// for it; in the person's folder a top with a .git has none.
	if top && w.up != nil {
		e, err := w.up(dir)
		if err != nil {
			return nil, err
		}
		if e != nil {
			return w.repoAbove(ctx, dir, e)
		}
	}
	work := filepath.Join(w.root, filepath.FromSlash(dir))
	// A .git in the tree wins: one an agent made in the copy is that repo
	// now, provided its git folder stays inside the copy (saved != nil). A
	// .git file whose gitdir resolves outside the copy is not followed, so a
	// turn cannot make the checkpoint read a repo outside its copy. The git
	// folder kept at Open stands in where the copy holds no usable .git (a
	// worktree's or a submodule's at the top, whose .git file went, and every
	// repo below the top).
	gitDir := ""
	fromTree := false
	if hasGit {
		if w.copyRt == nil {
			if gd := gitDirOf(work); gd != "" {
				gitDir, fromTree = gd, true
			}
		} else if gd := w.copyRt.gitDirOf(work); gd != "" {
			gitDir, fromTree = gd, true
		}
	}
	if gitDir == "" && w.saved != nil {
		gitDir = w.saved(dir)
	}
	if !top && gitDir == "" {
		// A .git below the top that named no usable git folder (not a gitdir,
		// or one outside the copy) is treated as a plain file: this folder
		// stays under the repo above it.
		return nil, nil
	}
	// When walking a copy, any metadata file read from a tree-owned .git
	// folder is opened through w.copyRt (an os.Root handle confined to w.root)
	// so neither symlinks nor concurrent swaps can read outside the copy.
	// Metadata saved at Open (w.saved) and walks over the person's own folder
	// (w.saved == nil) stay trusted.
	var cr *copyRoot
	if fromTree {
		cr = w.copyRt
	}
	var cfg repoCfg
	common := ""
	if gitDir != "" {
		if cr != nil {
			common = cr.commonDir(gitDir)
		} else {
			common = commonDir(gitDir)
		}
		cd, err := w.scratch("")
		if err != nil {
			return nil, err
		}
		cfg, err = readRepoCfgWith(ctx, cd, gitDir, common, cr)
		if err != nil {
			return nil, err
		}
	}
	sd, err := w.scratch(cfg.format)
	if err != nil {
		return nil, err
	}
	var tracked []string
	exfile, exset := cfg.excludes, cfg.exset
	if gitDir != "" {
		if tracked, err = w.tracked(ctx, sd, work, gitDir, cr); err != nil {
			return nil, err
		}
	}
	// The excludes file: the built-in list at a folder's top, less what git
	// matches to a tracked file, then the repo's own excludes file, whose
	// rules (a "!" among them) win over the list as later lines do.
	var lines []string
	if top {
		var builtin []string
		for _, r := range gitBuiltinIgnore {
			if r != "/.git/" {
				builtin = append(builtin, r)
			}
		}
		// Every built-in rule is a folder at the top ("/name/"), so git needs
		// one tracked path under each top-level name to say which it takes.
		one := map[string]bool{}
		var samples []string
		for _, p := range tracked {
			if first, _, deep := strings.Cut(p, "/"); deep && !one[first] {
				one[first] = true
				samples = append(samples, p)
			}
		}
		used, err := w.matching(ctx, sd, builtin, samples)
		if err != nil {
			return nil, err
		}
		for i, r := range builtin {
			if !used[i] {
				lines = append(lines, r)
			}
		}
	}
	if gitDir != "" {
		// Set, even to "" (no excludes file), the repo's wins; unset, the
		// user's, as git reads them.
		if !exset {
			exfile = w.glob
		}
		if exfile != "" {
			if !filepath.IsAbs(exfile) {
				exfile = strings.TrimRight(work, string(filepath.Separator)) + string(filepath.Separator) + exfile // as git reads it: from the work tree's top
			}
			var b []byte
			var err error
			if cr != nil && exset {
				// A core.excludesFile set in a copy's own .git config must not
				// read outside the copy either.
				b, err = cr.readFile(exfile)
			} else {
				b, err = os.ReadFile(exfile)
			}
			if err == nil {
				lines = append(lines, strings.TrimRight(string(b), "\n"))
			}
		}
		// The repo's info/exclude, read only after the list was matched, so
		// none of its rules hides a built-in one git matched.
		infoEx := filepath.Join(common, "info", "exclude")
		var b []byte
		var err error
		if cr != nil {
			b, err = cr.readFile(infoEx)
		} else {
			b, err = os.ReadFile(infoEx)
		}
		if err == nil {
			if err := os.WriteFile(filepath.Join(sd, "info", "exclude"), b, 0o600); err != nil {
				return nil, err
			}
		}
	}
	excludes := filepath.Join(sd, "excludes")
	if err := os.WriteFile(excludes, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return nil, err
	}
	w.regs[dir] = w.args(sd, work, excludes)
	want := map[string]bool{}
	for _, p := range tracked {
		want[path.Join(dir, p)] = true
	}
	return spelled(w.root, want)
}

// args are the sealed git arguments of the scratch git folder sd over the work
// tree work, its excludes file excludes.
func (w *gitWork) args(sd, work, excludes string) []string {
	args := w.s.gitBaseArgsWT(work)
	args[0] = "--git-dir=" + sd
	for i, a := range args {
		if a == "core.excludesFile=/dev/null" {
			args[i] = "core.excludesFile=" + excludes
		}
	}
	return append(append(args, w.fold...), "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false")
}

// git runs git through the scratch folder sd over work, reading index.
func (w *gitWork) git(ctx context.Context, sd, work, index string, args ...string) ([]byte, error) {
	cmd := privateGit(ctx, append(w.args(sd, work, "/dev/null"), args...)...)
	cmd.Dir = work
	cmd.Env = append(sealedGitEnv(), "GIT_INDEX_FILE="+index)
	return cmd.Output()
}

// repoCfg is what a repo's config says about which files are the work: the
// object format, core.excludesFile (exset: set, "" among the values, when git
// then reads no excludes file, never the user's), and how it compares names.
type repoCfg struct {
	format, excludes       string
	exset                  bool
	ignoreCase, precompose bool
	// sparseIndex: index.sparse is on, so git may write the index sparse,
	// some folders as one entry only the repo's objects expand.
	sparseIndex bool
}

// readRepoCfg is the repoCfg of the repo whose git folder is gitDir, read as
// git reads it: its common config, then, with extensions.worktreeConfig, the
// git folder's own config.worktree over it (a linked worktree's settings).
// Each file is read by git from that file only (nothing run, no includes),
// with the empty scratch git folder sd as git's own (configGit).
func readRepoCfg(ctx context.Context, sd, gitDir string) repoCfg {
	c, _ := readRepoCfgWith(ctx, sd, gitDir, commonDir(gitDir), nil)
	return c
}

func readRepoCfgWith(ctx context.Context, sd, gitDir, common string, cr *copyRoot) (repoCfg, error) {
	var c repoCfg
	cfg := filepath.Join(common, "config")
	if cr != nil {
		dst := filepath.Join(sd, "repo.config")
		if err := cr.copyRegular(cfg, dst); err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errOutsideCopy) || errors.Is(err, errNotRegular) {
				return c, nil
			}
			return c, err
		}
		cfg = dst
	}
	readCfgFile(ctx, sd, cfg, &c)
	if v, set := configBool(ctx, sd, cfg, "extensions.worktreeConfig"); set && v {
		wt := filepath.Join(gitDir, "config.worktree")
		if cr != nil {
			dst := filepath.Join(sd, "repo.config.worktree")
			if err := cr.copyRegular(wt, dst); err != nil {
				if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errOutsideCopy) || errors.Is(err, errNotRegular) {
					return c, nil
				}
				return c, err
			}
			wt = dst
		}
		readCfgFile(ctx, sd, wt, &c)
	}
	return c, nil
}

// readCfgFile sets in c what the config file sets, and leaves the rest.
func readCfgFile(ctx context.Context, sd, config string, c *repoCfg) {
	if _, err := os.Stat(config); err != nil {
		return
	}
	if out, err := configGit(ctx, sd, "--no-includes", "--file", config, "--path", "--get-regexp", `^(extensions\.objectformat|core\.excludesfile)$`); err == nil {
		for _, l := range strings.Split(string(out), "\n") {
			k, v, _ := strings.Cut(l, " ")
			switch strings.ToLower(k) {
			case "extensions.objectformat":
				c.format = strings.ToLower(strings.TrimSpace(v))
			case "core.excludesfile":
				c.excludes, c.exset = strings.TrimSpace(v), true
			}
		}
	}
	// The yes-or-no settings, read as git reads them (a bare key, 2, on),
	// on their own: under --path a bare key fails the whole read.
	if v, set := configBool(ctx, sd, config, "core.ignorecase"); set {
		c.ignoreCase = v
	}
	if v, set := configBool(ctx, sd, config, "core.precomposeunicode"); set {
		c.precompose = v
	}
	if v, set := configBool(ctx, sd, config, "index.sparse"); set {
		c.sparseIndex = v
	}
}

// configBool is key's value in the config file as git reads a yes or no,
// and whether the file sets it.
func configBool(ctx context.Context, sd, config, key string) (bool, bool) {
	out, err := configGit(ctx, sd, "--no-includes", "--file", config, "--type=bool", "--get", key)
	if err != nil {
		return false, false
	}
	return strings.TrimSpace(string(out)) == "true", true
}

// configGit runs git config with args, sealed from the person's settings.
// The empty scratch git folder sd is git's own, named and run in, so git
// never looks for a repo from the process's folder, which can be the
// person's.
func configGit(ctx context.Context, sd string, args ...string) ([]byte, error) {
	cmd := privateGit(ctx, append([]string{"--git-dir=" + sd, "config"}, args...)...)
	cmd.Dir = sd
	cmd.Env = sealedGitEnv()
	return cmd.Output()
}

// matching says which of rules (by index) git, as names compare here, takes
// to leave out one of paths. git runs against an empty work tree, so only the
// rules are read.
func (w *gitWork) matching(ctx context.Context, sd string, rules, paths []string) (map[int]bool, error) {
	used := map[int]bool{}
	if len(paths) == 0 {
		return used, nil
	}
	file := filepath.Join(sd, "builtin")
	if err := os.WriteFile(file, []byte(strings.Join(rules, "\n")+"\n"), 0o600); err != nil {
		return nil, err
	}
	empty := filepath.Join(sd, "empty")
	if err := os.Mkdir(empty, 0o700); err != nil {
		return nil, err
	}
	cmd := privateGit(ctx, append(w.args(sd, empty, file), "check-ignore", "--no-index", "-v", "-z", "--stdin")...)
	cmd.Dir = empty
	env := sealedGitEnv()
	for i, kv := range env {
		if kv == "GIT_LITERAL_PATHSPECS=1" {
			env[i] = "GIT_LITERAL_PATHSPECS=0"
		}
	}
	cmd.Env = env
	var in strings.Builder
	for _, p := range paths {
		in.WriteString("./" + p + "\x00")
	}
	cmd.Stdin = strings.NewReader(in.String())
	var b bytes.Buffer
	cmd.Stdout = &b
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			return nil, gitErr(ctx)
		}
	}
	// Records of four fields: source, line, pattern, path.
	f := strings.Split(b.String(), "\x00")
	for k := 0; k+3 < len(f); k += 4 {
		if f[k] != file {
			continue
		}
		if n, err := strconv.Atoi(f[k+1]); err == nil && n >= 1 && n <= len(rules) {
			used[n-1] = true
		}
	}
	return used, nil
}

// ignored asks each path's own repo, all of one repo's paths at once.
func (w *gitWork) ignored(ctx context.Context, paths []string) (map[string]bool, error) {
	groups := map[string][]string{}
	for _, p := range paths {
		d, ok := w.owner(p)
		if !ok {
			continue // the top of a copy of several: the folders, never left out
		}
		rel := p
		if d != "" {
			rel = p[len(d)+1:]
		}
		groups[d] = append(groups[d], rel)
	}
	out := map[string]bool{}
	for d, rels := range groups {
		src := filepath.Join(w.root, filepath.FromSlash(d))
		work, ask := src, rels
		var asked map[string]string // the frame's asked path: the path it is for
		fr := w.frames[d]
		if fr != nil {
			// A folder inside a repo: asked in its frame, at its path in the
			// repo, its own .gitignore files copied in first (enclosing.go).
			if err := fr.mirror(src, rels); err != nil {
				return nil, err
			}
			work, ask = fr.dir, make([]string, len(rels))
			back := map[string]string{}
			for i, r := range rels {
				ask[i] = fr.ask(r)
				back[ask[i]] = r
			}
			asked = back
		}
		got, err := checkIgnore(ctx, w.regs[d], work, ask)
		if err != nil {
			return nil, err
		}
		for r := range got {
			if fr != nil {
				r = asked[r]
			}
			if d != "" {
				r = d + "/" + r
			}
			out[r] = true
		}
	}
	return out, nil
}

// owner is the deepest repo folder strictly above p (a folder ends in /).
func (w *gitWork) owner(p string) (string, bool) {
	q := strings.TrimSuffix(p, "/")
	for d := path.Dir(q); ; d = path.Dir(d) {
		if d == "." {
			d = ""
		}
		if _, ok := w.regs[d]; ok {
			return d, true
		}
		if d == "" {
			return "", false
		}
	}
}

// gitDirOf is the git folder of the repo whose work tree is work, as git finds
// it: work/.git when a folder, else the folder a .git file names, relative to
// work; "" when there is none.
func gitDirOf(work string) string {
	p := filepath.Join(work, ".git")
	fi, err := os.Lstat(p)
	if err != nil {
		return ""
	}
	if fi.IsDir() {
		return p
	}
	if !fi.Mode().IsRegular() {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	g, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
	if !ok {
		return ""
	}
	g = strings.TrimSpace(g)
	if !filepath.IsAbs(g) {
		g = filepath.Join(work, g)
	}
	return filepath.Clean(g)
}

// folderGitDir is where the copy keeps the git folder of the folder at top
// (saveFolderGit).
func (s *Space) folderGitDir(top string) string {
	if top == "" {
		return filepath.Join(s.state(), "folder-git", "one")
	}
	return filepath.Join(s.state(), "folder-git", "of", top)
}

// saveFolderGit keeps, for a folder of the person's with a .git (a clone's
// folder, or a worktree's or a submodule's file), what git reads of its repo
// to answer which files are the work (saveGitRules). The copy's top gets a
// repo of its own, whose index says the same; where none can be built (a
// store with alternates, one git cannot read) these rules still say it, so a
// tracked file in a folder left out by default (build/) stays the work. A
// .git file is read relative to the folder in the person's folder (src), as
// git reads it.
func saveFolderGit(src, dst string) error {
	return saveGitRules(gitDirOf(src), dst)
}

// saveGitRules keeps, in dst, what git reads of the repo whose git folder is
// gitDir to answer which files are the work: the index (and a split index's
// shared part), the config and info/exclude. dst is made new each time,
// in a scratch folder beside it renamed into place once whole, so a folder
// at dst is only ever a whole one (a clean of an old copy stopped part way
// takes one there as saved). An empty gitDir (no git folder git could find)
// keeps nothing.
func saveGitRules(gitDir, dst string) error {
	if gitDir == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".part-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := writeGitRules(gitDir, tmp); err != nil {
		return err
	}
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// writeGitRules writes saveGitRules's files into the empty folder dst.
func writeGitRules(gitDir, dst string) error {
	if err := os.MkdirAll(filepath.Join(dst, "info"), 0o700); err != nil {
		return err
	}
	if err := copyIndex(filepath.Join(gitDir, "index"), filepath.Join(dst, "index")); err != nil {
		return err
	}
	shared, _ := filepath.Glob(filepath.Join(gitDir, "sharedindex.*"))
	for _, f := range shared {
		if err := copyIndex(f, filepath.Join(dst, filepath.Base(f))); err != nil {
			return err
		}
	}
	common := commonDir(gitDir)
	// A linked worktree's own config.worktree is its git folder's, beside
	// the common files (readRepoCfg).
	for _, f := range []struct{ from, name string }{
		{common, "config"}, {common, filepath.Join("info", "exclude")}, {gitDir, "config.worktree"},
	} {
		b, err := os.ReadFile(filepath.Join(f.from, f.name))
		if errors.Is(err, fs.ErrNotExist) {
			continue // a repo need not have one
		}
		if err != nil {
			return errNotRead // saved without it, its rules would read as whole
		}
		if err := os.WriteFile(filepath.Join(dst, f.name), b, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// gitOr is the context's error when it was stopped, else err.
func gitOr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
