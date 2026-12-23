package isolation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/text/unicode/norm"

	"github.com/staysup/agentbus/workspace"
)

// A folder inside a git repo, not at its top (one package of a monorepo), is
// the work as git says when it runs in that folder (#428). The nearest repo
// above the folder decides, as git finds it walking up from there:
//
//   - Its index says what is tracked: each entry under the folder's path from
//     the repo's top is a file of the folder's, and always the work. The path
//     is compared as git compares it, by that repo's core.ignorecase and
//     core.precomposeunicode, so a case or Unicode spelling of the folders
//     between the repo's top and the folder that differs from the index's
//     still finds its files.
//   - Its rules say what else is left out: the .gitignore files from the
//     repo's top down to the folder's parent (outside the copy), the
//     folder's own and those below it (in the copy), its info/exclude, its
//     core.excludesFile (relative to the repo's top), else the user's. git
//     reads them all at once in a scratch folder laid out as the repo is
//     (frame), so their order and a folder one of them leaves out are git's
//     own. The built-in list (gitBuiltinIgnore) is not read: it is for a
//     folder with no repo.
//   - A repo below the folder keeps its own rules, as before (gitwork.go), and
//     none of the enclosing repo's reaches into it.
//   - A folder whose own top holds a .git is a repo's top, never inside one.
//     A .git file above (a submodule, a worktree) is read as git reads it
//     (gitDirOf, commonDir).
//
// What is read when: at Open, and again by each update that lands, the copy
// keeps what it needs of the enclosing repo in its state (saveEnclosing,
// readEnclosing), Open's once and each update's under the commits of its
// merge and its theirs (keepEnclosing), and a checkpoint reads the one
// nearest on its line (upRoot): the files its index tracks under the
// folder, its config (a linked worktree's config.worktree too) and
// info/exclude, the .gitignore files above the folder, its core.excludesFile
// when that names a file in the repo outside the folder, and where the
// folder sits. Every checkpoint of the copy reads that, as a worktree's top
// keeps its repo's rules (saveFolderGit). The person's side of an update and
// an apply reads the repo live from the person's folder. The copy never
// holds or writes the enclosing repo's .git.
//
// A sparse index holds a folder outside its cone as one entry that only the
// repo's objects expand. The index is read with those objects lent
// read-only (enclosedTracked), and a read git could not finish (a partial
// clone missing a tree) fails, never answers part of the index.
//
// Names: the path between the repo's top and the folder is matched to the
// index as the repo's git matches it (core.ignorecase,
// core.precomposeunicode), and the rules are asked about each path as that
// git sees it, composed where it composes names.
//
// Not followed: git's stop at a file-system boundary and
// GIT_CEILING_DIRECTORIES, which are the person's environment, not the
// repo's.

// enclosing is the repo above a folder.
type enclosing struct {
	gitDir string // the repo's git folder, or the rules of it kept at Open
	top    string // the repo's work-tree top, in the person's folder
	prefix string // slash path from top to the folder, as the folders list it
	above  string // a folder with the .gitignore files above the folder, at their paths from top
	// saved: kept at Open, when excludes is the repo's core.excludesFile as
	// it was then ("" for none), if it names a file in the repo outside the
	// folder.
	saved    bool
	excludes string
	tracked  []string // saved: what the repo tracked under the folder at Open, by path from it
}

// enclosingAt is where the folder sits in its repo, as kept at Open.
type enclosingAt struct {
	Top    string `json:"top"`
	Prefix string `json:"prefix"`
}

// excludesIn is the file the repo's core.excludesFile names, relative to the
// repo's top, when it is in the repo outside the folder: the one rule file
// of the repo's that is neither in its git folder nor in the copy. "" for
// any other (none, absolute, or in the folder, read from the copy).
func (e *enclosing) excludesIn(rel string) string {
	if rel == "" || filepath.IsAbs(rel) {
		return ""
	}
	f := filepath.Join(e.top, rel)
	folder := filepath.Join(e.top, filepath.FromSlash(e.prefix))
	if r, err := filepath.Rel(folder, f); err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return ""
	}
	return f
}

// findEnclosing is the nearest repo strictly above the folder, as git finds
// it: the first folder up from it holding a .git that names a git folder.
// None when the folder's own top holds a .git (it is a repo's top) or no
// folder above holds one.
func findEnclosing(folder string) (*enclosing, error) {
	dir, err := filepath.EvalSymlinks(filepath.Clean(folder))
	if err != nil {
		return nil, errNotRead
	}
	if holdsGit(dir) {
		return nil, nil
	}
	for d := dir; ; {
		parent := filepath.Dir(d)
		if parent == d {
			return nil, nil
		}
		if holdsGit(parent) {
			if gd := gitDirOf(parent); gd != "" && isGitDir(gd) {
				rel, err := filepath.Rel(parent, dir)
				if err != nil {
					return nil, errNotRead
				}
				return &enclosing{gitDir: gd, top: parent, prefix: listedPath(parent, filepath.ToSlash(rel)), above: parent}, nil
			}
		}
		d = parent
	}
}

// isGitDir says whether gd is a git folder: a folder with a HEAD.
func isGitDir(gd string) bool {
	fi, err := os.Stat(gd)
	if err != nil || !fi.IsDir() {
		return false
	}
	_, err = os.Stat(filepath.Join(gd, "HEAD"))
	return err == nil
}

// listedPath is rel, a slash path under root, named as each folder on the
// way lists it: a name the listing holds as written stays; else the listed
// name that is another spelling of it (workspace.SameName) and the same
// folder on disk. A folder that cannot be listed keeps the name as written.
func listedPath(root, rel string) string {
	dir := root
	var out []string
	for _, c := range strings.Split(rel, "/") {
		name := c
		if des, err := os.ReadDir(dir); err == nil {
			found := false
			for _, de := range des {
				if de.Name() == c {
					found = true
					break
				}
			}
			if !found {
				if fi, err := os.Stat(filepath.Join(dir, c)); err == nil {
					for _, de := range des {
						if !workspace.SameName(de.Name(), c) {
							continue
						}
						if fn, err := os.Stat(filepath.Join(dir, de.Name())); err == nil && os.SameFile(fi, fn) {
							name = de.Name()
							break
						}
					}
				}
			}
		}
		out = append(out, name)
		dir = filepath.Join(dir, name)
	}
	return strings.Join(out, "/")
}

// upDir is where a copy keeps the enclosing repo of the folder at top as
// read at Open (saveEnclosing).
func (s *Space) upDir(top string) string {
	return upDirIn(filepath.Join(s.state(), "folder-git", "up"), top)
}

// upDirIn is where, under root, the enclosing repo of the folder at top is
// kept: Open's root, or an update's (upAt).
func upDirIn(root, top string) string {
	if top == "" {
		return filepath.Join(root, "one")
	}
	return filepath.Join(root, "of", top)
}

// saveEnclosing keeps at dst what the copy of the person's folder src needs
// of the repo above it, when one is: the repo's rules (writeGitRules), the
// .gitignore files above the folder (copyAbove) and where the folder sits.
// dst is made whole in a scratch folder beside it, then renamed into place.
func saveEnclosing(src, dst string) error {
	e, err := findEnclosing(src)
	if err != nil || e == nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".part-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := writeGitRules(e.gitDir, filepath.Join(tmp, "git")); err != nil {
		return err
	}
	if err := copyAbove(e.above, e.prefix, filepath.Join(tmp, "above")); err != nil {
		return err
	}
	// What the repo tracks under the folder, as its index says now: the
	// copy reads this list, never the index, which a sparse index can hold
	// in a form only the repo's objects expand.
	cd, err := makeScratch(filepath.Join(tmp, "cfg"), "")
	if err != nil {
		return err
	}
	cfg := readRepoCfg(context.Background(), cd, e.gitDir)
	sd, err := makeScratch(filepath.Join(tmp, "scratch"), cfg.format)
	if err != nil {
		return err
	}
	tracked, err := enclosedTracked(context.Background(), sd, e, cfg)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, "tracked"), []byte(strings.Join(tracked, "\x00")), 0o600); err != nil {
		return err
	}
	// The repo's excludes file, as it is now, where the copy holds none.
	if cfg.exset {
		if f := e.excludesIn(cfg.excludes); f != "" {
			b, err := os.ReadFile(f)
			if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
				return errNotRead
			}
			if err == nil {
				if err := os.WriteFile(filepath.Join(tmp, "excludes"), b, 0o600); err != nil {
					return err
				}
			}
		}
	}
	b, err := json.Marshal(enclosingAt{Top: e.top, Prefix: e.prefix})
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, "at.json"), b, 0o600); err != nil {
		return err
	}
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// readEnclosing reads, beside an update's theirs, the repo above each of
// the person's folders as it is now, into tmp: what keepEnclosing keeps for
// the merge and the checkpoints after it. Theirs takes what that
// repo tracks now (a file force-added since Open), so the copy's later
// checkpoints must read the same list, or a file of theirs the copy
// removes and makes again is left out and its removal applied (Codex's
// review, 2026-12-13).
func (s *Space) readEnclosing(folders FolderPaths, tmp string) error {
	tops := map[string]string{"": s.Ref}
	if len(s.Folders) > 0 {
		tops = map[string]string{}
		for _, f := range s.Folders {
			tops[f.Name] = f.Ref
		}
	}
	for top, ref := range tops {
		src, ok := folders(ref)
		if !ok {
			return ErrNoFolder
		}
		// A folder not where it was refuses the update, as theirs does
		// (commitTheirs): its files are out of reach, not unreadable.
		if fi, err := os.Stat(src); err != nil || !fi.IsDir() {
			return ErrNoFolder
		}
		if err := saveEnclosing(src, stagedUpDir(tmp, top)); err != nil {
			return err
		}
	}
	return nil
}

// stagedUpDir is where readEnclosing reads the repo above the folder at top.
func stagedUpDir(tmp, top string) string {
	return upDirIn(filepath.Join(tmp, "up"), top)
}

// keepEnclosing keeps what readEnclosing read in tmp as the repo above
// each folder for the update's two checkpoints, the merge (merged) and
// theirs, and for every checkpoint after either (upRoot). The caller does
// this before the refs move. What a checkpoint reads belongs to the line of
// commits it is on, so a discard, a failed update and a fork each read the
// list of the files their checkpoints hold, with nothing to put back
// (Codex's reviews, 2026-12-13: a newer list kept after a failed update, and
// after a discard back past an update, left a file out of a checkpoint, and
// the apply removed the person's file). Theirs gets its own: a fork made at
// theirs is on theirs' line, which never reaches the merge, and read Open's
// list before (Codex's review, 2026-12-13).
func (s *Space) keepEnclosing(ctx context.Context, tmp, merged, theirs string) error {
	src := filepath.Join(tmp, "up")
	// The folder is there even when no folder is inside a repo now: it
	// says that from this commit on, none is.
	if err := os.MkdirAll(src, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.upAt(merged)), 0o700); err != nil {
		return err
	}
	// Theirs' first, copied whole in a scratch folder beside it, then
	// renamed into place; the merge's takes what was read.
	part, err := os.MkdirTemp(filepath.Dir(s.upAt(theirs)), ".part-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(part)
	if _, _, err := copyTree(context.WithValue(ctx, strictCopy{}, true), src, filepath.Join(part, "up")); err != nil {
		return err
	}
	for _, m := range []struct{ from, commit string }{{filepath.Join(part, "up"), theirs}, {src, merged}} {
		dst := s.upAt(m.commit)
		if err := os.RemoveAll(dst); err != nil {
			return err
		}
		if err := os.Rename(m.from, dst); err != nil {
			return err
		}
	}
	return nil
}

// upAt is where an update whose merge is commit keeps the repo above each
// folder (keepEnclosing).
func (s *Space) upAt(commit string) string {
	return filepath.Join(s.state(), "folder-git", "up", "at", commit)
}

// upRoot is the root that upDirIn reads for the copy as it stands: that of
// the nearest update on HEAD's line of first parents (each merge's first
// parent is the copy's own line), or Open's when no update is on it.
func (s *Space) upRoot(ctx context.Context) (string, error) {
	open := filepath.Join(s.state(), "folder-git", "up")
	if !s.hasShadow() || !exists(filepath.Join(open, "at")) {
		return open, nil
	}
	out, err := s.shadowGit(ctx, "rev-list", "--first-parent", "HEAD", "--")
	if err != nil {
		return "", err
	}
	for _, oid := range strings.Fields(string(out)) {
		if at := s.upAt(oid); exists(at) {
			return at, nil
		}
	}
	return open, nil
}

// pruneEnclosing removes what updates kept for merges no longer reachable
// from HEAD (reachable), as their checkpoints are pruned.
func (s *Space) pruneEnclosing(reachable map[string]bool) error {
	dir := filepath.Join(s.state(), "folder-git", "up", "at")
	des, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, de := range des {
		if !reachable[de.Name()] {
			if err := os.RemoveAll(filepath.Join(dir, de.Name())); err != nil {
				return err
			}
		}
	}
	return nil
}

// savedEnclosing is the enclosing repo kept at dst, or none.
func savedEnclosing(dst string) (*enclosing, error) {
	b, err := os.ReadFile(filepath.Join(dst, "at.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errNotRead
	}
	var at enclosingAt
	if err := json.Unmarshal(b, &at); err != nil || at.Prefix == "" {
		return nil, errNotRead
	}
	e := &enclosing{gitDir: filepath.Join(dst, "git"), top: at.Top, prefix: at.Prefix, above: filepath.Join(dst, "above"), saved: true}
	b, err = os.ReadFile(filepath.Join(dst, "tracked"))
	if err != nil {
		return nil, errNotRead
	}
	for _, p := range strings.Split(string(b), "\x00") {
		if p != "" {
			e.tracked = append(e.tracked, p)
		}
	}
	if exists(filepath.Join(dst, "excludes")) {
		e.excludes = filepath.Join(dst, "excludes")
	}
	return e, nil
}

// copyAbove copies the .gitignore files of the folders from the top of from
// down to prefix's parent into to, at the same paths. Only a regular file
// counts: git does not follow a .gitignore that is a link.
func copyAbove(from, prefix, to string) error {
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	parts := strings.Split(prefix, "/")
	dir := ""
	for i := range parts {
		if err := copyIgnoreFile(filepath.Join(from, filepath.FromSlash(dir)), filepath.Join(to, filepath.FromSlash(dir))); err != nil {
			return err
		}
		dir = path.Join(dir, parts[i])
	}
	return nil
}

// copyIgnoreFile copies the folder src's .gitignore into the folder dst,
// when it is a regular file.
func copyIgnoreFile(src, dst string) error {
	p := filepath.Join(src, ".gitignore")
	fi, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil // no such file, or its folder is gone
	}
	if err != nil {
		return errNotRead
	}
	if !fi.Mode().IsRegular() {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return errNotRead
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dst, ".gitignore"), b, 0o600)
}

// frame is the scratch work tree git reads an enclosing repo's rules in: the
// .gitignore files above the folder at their paths, and the folder's own,
// copied in as a walk reaches each folder, at prefix.
type frame struct {
	dir    string
	prefix string
	nfc    bool // the repo composes names (core.precomposeunicode): ask in composed form
	seen   map[string]bool
}

// ask is the path git is asked about for rel, a path under the folder: at
// the folder's path in the repo, composed where the repo's git composes the
// names it reads from a folder, as git there would see it.
func (f *frame) ask(rel string) string {
	p := f.prefix + "/" + rel
	if f.nfc {
		p = norm.NFC.String(p)
	}
	return p
}

// mirror copies into the frame the .gitignore of every folder above each of
// rels (slash paths under the folder, a folder's ending in /), once each, by
// copyOne (the folder, "." its top; where its file goes).
func (f *frame) mirror(copyOne func(dir, at string) error, rels []string) error {
	for _, rel := range rels {
		for d := path.Dir(strings.TrimSuffix(rel, "/")); !f.seen[d]; d = path.Dir(d) {
			f.seen[d] = true
			at := filepath.Join(f.dir, filepath.FromSlash(f.prefix))
			if d != "." {
				at = filepath.Join(at, filepath.FromSlash(d))
			}
			if err := copyOne(d, at); err != nil {
				return err
			}
			if d == "." {
				break
			}
		}
	}
	return nil
}

// mirrorIgnores copies into the mirror m the .gitignore of every folder
// above each of rels, by copyOne, as frame.mirror does with no prefix. A
// folder copied before is copied again: the mirror holds what the walk saw
// last.
func mirrorIgnores(copyOne func(dir, at string) error, m string, rels []string) error {
	seen := map[string]bool{}
	for _, rel := range rels {
		for d := path.Dir(strings.TrimSuffix(rel, "/")); !seen[d]; d = path.Dir(d) {
			seen[d] = true
			at := m
			if d != "." {
				at = filepath.Join(m, filepath.FromSlash(d))
			}
			if err := copyOne(d, at); err != nil {
				return err
			}
			if d == "." {
				break
			}
		}
	}
	return nil
}

// copyIgnoreFileIn is copyIgnoreFile of the folder dir of rt (slash, "."
// or "" its top), read through rt.
func copyIgnoreFileIn(rt *os.Root, dir, dst string) error {
	p := path.Join(dir, ".gitignore")
	fi, err := rt.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil // no such file, or its folder is gone
	}
	if err != nil {
		return errNotRead
	}
	if !fi.Mode().IsRegular() {
		return nil
	}
	f, err := workspace.OpenIn(rt, p, fi)
	if errors.Is(err, workspace.ErrChanged) || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errNotRead
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		return errNotRead
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dst, ".gitignore"), b, 0o600)
}

// repoAbove is repo for the top dir of a folder inside the repo e: what it
// tracks under the folder, and its rules read in a frame.
func (w *gitWork) repoAbove(ctx context.Context, dir string, e *enclosing) (map[string]bool, error) {
	common := commonDir(e.gitDir)
	cd, err := w.scratch("")
	if err != nil {
		return nil, err
	}
	cfg := readRepoCfg(ctx, cd, e.gitDir)
	sd, err := w.scratch(cfg.format)
	if err != nil {
		return nil, err
	}
	fr := &frame{dir: sd + "-frame", prefix: e.prefix, nfc: cfg.precompose, seen: map[string]bool{}}
	if err := copyAbove(e.above, e.prefix, fr.dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(fr.dir, filepath.FromSlash(e.prefix)), 0o700); err != nil {
		return nil, err
	}
	tracked := e.tracked
	if !e.saved {
		if tracked, err = enclosedTracked(ctx, sd, e, cfg); err != nil {
			return nil, err
		}
	}
	var lines []string
	exfile := cfg.excludes
	if !cfg.exset {
		exfile = w.glob
	}
	if exfile != "" && !filepath.IsAbs(exfile) {
		// As git reads it, from the repo's top: in the repo outside the
		// folder, the copy reads it as kept at Open; in the folder, from
		// this tree.
		if out := e.excludesIn(exfile); out != "" {
			exfile = out
			if e.saved {
				exfile = e.excludes
			}
		} else {
			rest, _ := filepath.Rel(filepath.Join(e.top, filepath.FromSlash(e.prefix)), filepath.Join(e.top, exfile))
			if w.rt != nil {
				// In the copy: read through it, or not at all.
				if b, ok := w.readCopy(rest, dir); ok {
					lines = append(lines, strings.TrimRight(string(b), "\n"))
				}
				exfile = ""
			} else {
				exfile = filepath.Join(w.root, filepath.FromSlash(dir), rest)
			}
		}
	}
	if exfile != "" {
		if b, err := os.ReadFile(exfile); err == nil {
			lines = append(lines, strings.TrimRight(string(b), "\n"))
		}
	}
	if b, err := os.ReadFile(filepath.Join(common, "info", "exclude")); err == nil {
		if err := os.WriteFile(filepath.Join(sd, "info", "exclude"), b, 0o600); err != nil {
			return nil, err
		}
	}
	excludes := filepath.Join(sd, "excludes")
	if err := os.WriteFile(excludes, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return nil, err
	}
	// Names compare as the enclosing repo's git compares them, after the
	// copy's own (w.fold).
	w.regs[dir] = append(w.args(sd, fr.dir, excludes),
		"-c", "core.ignorecase="+strconv.FormatBool(cfg.ignoreCase),
		"-c", "core.precomposeunicode="+strconv.FormatBool(cfg.precompose))
	w.frames[dir] = fr
	want := map[string]bool{}
	for _, p := range tracked {
		want[path.Join(dir, p)] = true
	}
	return w.spelled(want)
}

// enclosedTracked is what the index of the repo e tracks under the folder,
// by path from the folder, the folder's path compared as git compares it by
// the repo's config. git reads the index through the scratch folder sd.
//
// A sparse index holds a folder outside its cone as one entry, a tree only
// the repo's objects expand. Plain ls-files expands it, but where a tree is
// missing (a partial clone) it lists the rest and exits 0, so a part would
// pass for the whole. So the index is read unexpanded (ls-files --sparse,
// git 2.35), and each folder entry on the folder's path is expanded by
// ls-tree with the repo's objects lent read-only, which fails on a missing
// tree. Only exit codes count: what git writes on its error stream is not
// read, since a git program can write there on success (Apple's git shim
// writes when it cannot cache, in a wall; Codex's review, 2026-12-13).
//
// An older git has no --sparse. It reads the index expanded, and so is
// trusted only where no index can be sparse: index.sparse off.
func enclosedTracked(ctx context.Context, sd string, e *enclosing, cfg repoCfg) ([]string, error) {
	index := filepath.Join(e.gitDir, "index")
	fi, err := os.Stat(index)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !fi.Mode().IsRegular() {
		return nil, errIndex
	}
	empty := filepath.Join(sd, "empty")
	if err := os.MkdirAll(empty, 0o700); err != nil {
		return nil, err
	}
	git := func(args ...string) ([]byte, error) {
		cmd := privateGit(ctx, append([]string{"--git-dir=" + sd, "--work-tree=" + empty,
			"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false",
			"-c", "core.excludesFile=/dev/null", "-c", "core.attributesFile=/dev/null"}, args...)...)
		cmd.Dir = empty
		cmd.Env = append(sealedGitEnv(), "GIT_INDEX_FILE="+index,
			"GIT_ALTERNATE_OBJECT_DIRECTORIES="+quoteAlternate(filepath.Join(commonDir(e.gitDir), "objects")))
		out, err := cmd.Output()
		if err != nil {
			return nil, gitOr(ctx, errIndex)
		}
		return out, nil
	}
	var paths []string
	if (&Space{}).privateGitAtLeast(ctx, 2, 35) {
		// git expands a sparse index as it reads it unless its own repo
		// keeps one: cone-mode sparse settings and a patterns file, even an
		// empty one (checked on git 2.37.1, 2026-12-13). Expanded, a
		// missing tree is lost as before.
		if err := os.WriteFile(filepath.Join(sd, "info", "sparse-checkout"), nil, 0o600); err != nil {
			return nil, err
		}
		out, err := git("-c", "index.sparse=true", "-c", "core.sparseCheckout=true", "-c", "core.sparseCheckoutCone=true",
			"ls-files", "-z", "--sparse", "-s")
		if err != nil {
			return nil, err
		}
		for _, rec := range strings.Split(string(out), "\x00") {
			// "<mode> <object> <stage>\t<path>"
			meta, p, ok := strings.Cut(rec, "\t")
			if !ok {
				continue
			}
			if !strings.HasPrefix(meta, "040000 ") {
				paths = append(paths, p)
				continue
			}
			dir := strings.TrimSuffix(p, "/")
			if !onPath(dir, e.prefix, cfg) {
				continue
			}
			f := strings.Fields(meta)
			if len(f) != 3 {
				return nil, errIndex
			}
			sub, err := git("ls-tree", "-r", "-z", "--full-tree", "--name-only", f[1])
			if err != nil {
				return nil, err
			}
			for _, q := range strings.Split(string(sub), "\x00") {
				if q != "" {
					paths = append(paths, dir+"/"+q)
				}
			}
		}
	} else {
		if cfg.sparseIndex {
			return nil, errIndex
		}
		out, err := git("ls-files", "-z")
		if err != nil {
			return nil, err
		}
		paths = strings.Split(string(out), "\x00")
	}
	n := strings.Count(e.prefix, "/") + 1
	var tracked []string
	seen := map[string]bool{}
	for _, p := range paths {
		c := strings.SplitN(p, "/", n+1)
		if len(c) <= n {
			continue
		}
		if head := strings.Join(c[:n], "/"); samePrefix(head, e.prefix, cfg) && !seen[c[n]] {
			seen[c[n]] = true // an unmerged path is listed once per stage
			tracked = append(tracked, c[n])
		}
	}
	return tracked, nil
}

// onPath says whether the index's folder dir is the folder prefix, a folder
// above it, or one below it, compared as git compares names by the repo's
// config: a sparse folder entry worth expanding.
func onPath(dir, prefix string, cfg repoCfg) bool {
	d, p := strings.Split(dir, "/"), strings.Split(prefix, "/")
	k := min(len(d), len(p))
	return samePrefix(strings.Join(d[:k], "/"), strings.Join(p[:k], "/"), cfg)
}

// quoteAlternate quotes one path for GIT_ALTERNATE_OBJECT_DIRECTORIES in
// git's C style, which git unquotes in an entry that starts with a double
// quote (git 2.11.1 and later). Unquoted, git splits the list at every ':',
// so a repo under a folder named with one lent no objects.
func quoteAlternate(p string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(p); i++ {
		switch c := p[i]; {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c < 0x20 || c == 0x7f:
			fmt.Fprintf(&b, "\\%03o", c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// samePrefix says whether git, by the repo's config, takes the index's path a
// as the folder path b.
func samePrefix(a, b string, cfg repoCfg) bool {
	if a == b {
		return true
	}
	if cfg.precompose && cfg.ignoreCase {
		return workspace.SameName(a, b)
	}
	if cfg.precompose {
		return norm.NFC.String(a) == norm.NFC.String(b)
	}
	if cfg.ignoreCase {
		return strings.EqualFold(a, b)
	}
	return false
}

// scratch makes a scratch git folder of the object format format.
func (w *gitWork) scratch(format string) (string, error) {
	w.n++
	return makeScratch(filepath.Join(w.tmp, strconv.Itoa(w.n)), format)
}

// makeScratch makes sd an empty git folder of the object format format,
// which reads nothing of the person's.
func makeScratch(sd, format string) (string, error) {
	for _, sub := range []string{"info", "objects", "refs"} {
		if err := os.MkdirAll(filepath.Join(sd, sub), 0o700); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(filepath.Join(sd, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		return "", err
	}
	if format != "" && format != "sha1" {
		cfg := "[core]\n\trepositoryformatversion = 1\n[extensions]\n\tobjectformat = " + format + "\n"
		if err := os.WriteFile(filepath.Join(sd, "config"), []byte(cfg), 0o600); err != nil {
			return "", err
		}
	}
	return sd, nil
}

// tracked is what the index of the git folder gitDir holds, read through the
// scratch folder sd over work; none when there is no index.
func (w *gitWork) tracked(ctx context.Context, sd, work, gitDir string) ([]string, error) {
	index := filepath.Join(gitDir, "index")
	fi, err := os.Stat(index)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !fi.Mode().IsRegular() {
		return nil, errIndex
	}
	out, err := w.git(ctx, sd, work, index, "ls-files", "-z")
	if err != nil {
		return nil, gitOr(ctx, errIndex)
	}
	var tracked []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			tracked = append(tracked, p)
		}
	}
	return tracked, nil
}
