package isolation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
)

// One rule for git in a copy: no copy holds a .git taken from the person,
// at any depth, the top included, on any backend. Below the top no copy,
// fork, checkpoint, changeset or apply ever holds a .git (folder or file, in
// any case: isDotGit). At the top, the person's .git, folder or file, is
// replaced by a repo of the copy's own (standalone.go). Turns and commands
// get none of git's own variables (run's gitVar), so none points git in a
// copy back at the person's repo.
//
// A nested repo, a submodule, or a worktree made inside the person's folder
// (.worktrees/x) keeps its files in the copy, but not its .git:
//
//   - A .git file below the top names the person's own repo ("gitdir:
//     <repo>/.git/worktrees/x"), and a commit through it moves the person's
//     branch. A .git folder there is the person's nested repo itself; on the
//     overlay, whose record is every file, its hooks and config were the work,
//     and Apply wrote a turn's edits to them into the person's folder.
//   - None gets a repo of its own, as the top does. Git in the copy reads the
//     nested folder as a folder of the top's repo; a submodule's folder reads
//     as not checked out. One rule on every backend, with nothing built per
//     nested repo (a monorepo may hold dozens) and no repo below the top
//     that a backend recording every file could take for the work.
//   - What a turn changes there is still the work: the nested repo's rules
//     (its index, config and info/exclude) are kept in the copy's state, as a
//     worktree's are at the top (saveGitRules), and say which of its files
//     are the work at every checkpoint (gitWork), as the person's folder's
//     own .git says on the person's side of an update.
//
// Git itself never records a path through .git at any depth (verify_path),
// and records a nested repo as a gitlink only; rsync's -C leaves out .git/ at
// any depth. A .git a turn makes below the top is the turn's own while the
// turn runs; no checkpoint holds it, and a fork leaves it out as a copy does.

// leaveOutNestedGit removes every .git below the top of the copy dst, made
// from the folder src (the person's folder, or the copy a fork is made
// from). tops are the folders, by slash path from dst, whose .git is a top's
// and stays: dst itself always, and each folder of a copy of several. Before
// each goes, save, when not nil, names where the repo's rules are kept for
// that folder, by slash path from the top. With src "", dst was
// cloned from a copy a turn writes: the rules are read from dst itself,
// through an os.Root, and a pointer (a .git file's gitdir, a commondir) is
// followed only inside it (gitRulesIn). Otherwise they are read from the same
// folder of src, as git finds its git folder there. Links are never
// followed, and nothing under a .git is entered. A folder of dst that cannot
// be read fails it: a .git there would stay.
func leaveOutNestedGit(ctx context.Context, src, dst string, tops []string, save func(rel string) string) error {
	keep := map[string]bool{".": true}
	for _, t := range tops {
		keep[filepath.Clean(filepath.FromSlash(t))] = true
	}
	// Every .git below the top, found first, so each repo's rules are read
	// before any .git goes: a submodule's .git file can name a folder inside
	// the .git of a repo above it (inner/.git/modules/sub), which src may be
	// (a copy cleaned in place).
	// dst is a new copy: looked up through a root on it all the same.
	dt, err := os.OpenRoot(dst)
	if err != nil {
		return errNotRead
	}
	defer dt.Close()
	var found []string // each .git's path from dst, slash
	var walk func(dir *os.Root, rel string) error
	walk = func(dir *os.Root, rel string) error {
		names, err := folderNames(dir)
		if err != nil {
			return errNotRead
		}
		for _, n := range names {
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
			fi, err := dir.Lstat(n)
			if err != nil {
				return errNotRead
			}
			r := path.Join(rel, n)
			if isDotGit(n) {
				if !keep[filepath.Clean(filepath.FromSlash(dotOr(rel)))] {
					// A top's .git is the copy's own repo (standalone.go).
					found = append(found, r)
				}
				continue // nothing under a .git is entered
			}
			if !fi.IsDir() {
				continue
			}
			sub, err := openSub(dir, n, fi)
			if err != nil {
				return errNotRead
			}
			err = walk(sub, r)
			sub.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(dt, ""); err != nil {
		return err
	}
	if save != nil && src == "" {
		rt, err := os.OpenRoot(dst)
		if err != nil {
			return errNotRead
		}
		defer rt.Close()
		for _, p := range found {
			rel := dotOr(path.Dir(p))
			if err := saveGitRulesIn(rt, rel, save(rel)); err != nil {
				return err
			}
		}
	} else if save != nil {
		for _, p := range found {
			rel := filepath.FromSlash(dotOr(path.Dir(p)))
			// A .git file that cannot be read names a git folder not known:
			// never taken as none.
			if fi, err := os.Lstat(filepath.Join(src, rel, ".git")); err == nil && fi.Mode().IsRegular() {
				if _, err := os.ReadFile(filepath.Join(src, rel, ".git")); err != nil {
					return errNotRead
				}
			}
			gd := gitDirOf(filepath.Join(src, rel))
			fi, err := os.Stat(gd)
			if gd == "" || errors.Is(err, fs.ErrNotExist) || (err == nil && !fi.IsDir()) {
				continue
			}
			if err != nil {
				return errNotRead // there, perhaps, but not seen: never taken as gone
			}
			if err := saveGitRules(gd, save(filepath.ToSlash(rel))); err != nil {
				return err
			}
		}
	}
	for _, p := range found {
		if err := dt.RemoveAll(filepath.FromSlash(p)); err != nil {
			return err
		}
	}
	return nil
}

// dotOr is rel, or "." for the top ("").
func dotOr(rel string) string {
	if rel == "" {
		return "."
	}
	return rel
}

// tops are the folders of s whose .git is a top's: s.Root, or each folder of
// a copy of several.
func (s *Space) tops() []string {
	if len(s.Folders) == 0 {
		return []string{s.Root}
	}
	var out []string
	for _, f := range s.Folders {
		out = append(out, filepath.Join(s.Root, f.Name))
	}
	return out
}

// topNames are the tops of the copy as names in s.Root: "" for a copy of
// one folder, each folder's name for a copy of several.
func (s *Space) topNames() []string {
	if len(s.Folders) == 0 {
		return []string{""}
	}
	return s.placeNames()
}

// placeNames are the names of the folders of a copy of several, each a top
// whose .git stays; none for a copy of one folder.
func (s *Space) placeNames() []string {
	var out []string
	for _, f := range s.Folders {
		out = append(out, f.Name)
	}
	return out
}

// gitScratch is where a repo of the copy's own is built before it is put at
// a top (standaloneGit): in the copy's state, on the copy's disk.
func (s *Space) gitScratch() string { return filepath.Join(s.state(), "git-scratch") }

// nestedGitDir is where the copy keeps the rules of the repo whose folder is
// rel (slash path from the copy's top, never the top), by a hash of rel, so
// no name of the person's becomes a path of the copy's state.
func (s *Space) nestedGitDir(rel string) string {
	h := sha256.Sum256([]byte(rel))
	return filepath.Join(s.state(), "folder-git", "in", hex.EncodeToString(h[:]))
}

// oldGit says whether s is a copy or an overlay made before 0.6.11 (no
// NoGitBelow), which may hold a .git file or link below its top that names
// the person's repo. Load refuses it (ErrOldGit): it is never repaired.
func (s *Space) oldGit() bool {
	return (s.Backend == Copy || s.Backend == Overlay) && !s.NoGitBelow
}
