package isolation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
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
// that folder, by slash path from the top, and they are read from the same
// folder of src, as git finds its git folder there. Links are never
// followed, and nothing under a .git is entered. A folder of dst that cannot
// be read fails it: a .git there would stay.
func leaveOutNestedGit(ctx context.Context, src, dst string, tops []string, save func(rel string) string) error {
	return leaveOutGitBelow(ctx, src, dst, tops, save, "")
}

// leaveOutGitBelow is leaveOutNestedGit; with aside set, each .git folder is
// moved under aside, at its slash path from dst, rather than removed. A copy
// made before 0.6.11 can hold a turn's commits in a nested repo, on a branch
// no file in the copy shows, and they are kept there, in the copy's state,
// out of every checkpoint and changeset (leaveOutOldGit).
func leaveOutGitBelow(ctx context.Context, src, dst string, tops []string, save func(rel string) string, aside string) error {
	keep := map[string]bool{".": true}
	for _, t := range tops {
		keep[filepath.Clean(filepath.FromSlash(t))] = true
	}
	// Every .git below the top, found first, so each repo's rules are read
	// before any .git goes: a submodule's .git file can name a folder inside
	// the .git of a repo above it (inner/.git/modules/sub), which src may be
	// (a copy cleaned in place).
	var found []string
	err := filepath.WalkDir(dst, func(p string, d fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if err != nil {
			return errNotRead
		}
		if !isDotGit(d.Name()) || p == dst {
			return nil
		}
		rel, err := filepath.Rel(dst, filepath.Dir(p))
		if err != nil {
			return err
		}
		if !keep[rel] {
			// A top's .git is the copy's own repo (standalone.go).
			found = append(found, p)
		}
		if d.IsDir() {
			return fs.SkipDir // nothing under a .git is entered
		}
		return nil
	})
	if err != nil {
		return err
	}
	if save != nil {
		for _, p := range found {
			rel, _ := filepath.Rel(dst, filepath.Dir(p))
			// Only from a git folder that is there: a submodule's names a
			// folder in the .git of a repo above it, which a clean stopped
			// part way and run again has already moved aside, and the rules
			// that first run saved for it stay.
			if aside != "" && exists(save(filepath.ToSlash(rel))) {
				// The clean of an old copy saves each repo's rules once: a
				// run that stopped and runs again reads what that run left,
				// part removed, and never replaces what it saved.
				continue
			}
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
		if aside != "" {
			if fi, err := os.Lstat(p); err == nil && fi.IsDir() {
				rel, _ := filepath.Rel(dst, p)
				if err := keepAside(ctx, p, filepath.Join(aside, rel)); err != nil {
					return err
				}
				continue
			}
		}
		if err := os.RemoveAll(p); err != nil {
			return err
		}
	}
	return nil
}

// keepAside moves the folder p to to, whose parent it makes, by a rename, or,
// across a mount (an overlay's), by a copy into a scratch folder beside to
// that fails on any file it cannot read (strictCopy), renamed to to once
// whole, and then a removal of p. A folder at to is only
// ever a whole one, so a clean stopped part way and run again keeps it and
// finishes removing p.
func keepAside(ctx context.Context, p, to string) error {
	if exists(to) {
		return os.RemoveAll(p)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	if err := os.Rename(p, to); err == nil {
		return nil
	}
	return keepAsideByCopy(ctx, p, to)
}

// keepAsideByCopy is keepAside's way across a mount, where a rename fails.
func keepAsideByCopy(ctx context.Context, p, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(to), ".part-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if _, _, err := copyTree(context.WithValue(ctx, strictCopy{}, true), p, filepath.Join(tmp, "git")); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(tmp, "git"), to); err != nil {
		return err
	}
	return os.RemoveAll(p)
}

// oldTopGit is where a copy made before 0.6.11 keeps the .git its clean
// replaced at the top folder top (rebuildOwnTop): reflogs and stashes are
// not carried into the new repo, and are not lost.
func (s *Space) oldTopGit(top string) string {
	rel, _ := filepath.Rel(s.Root, top)
	return filepath.Join(s.state(), "old-top-git", filepath.ToSlash(rel), ".git")
}

// oldNestedGit is where a copy made before 0.6.11 keeps the .git folders
// below its tops that its clean moved out (leaveOutGitBelow).
func (s *Space) oldNestedGit() string { return filepath.Join(s.state(), "old-nested-git") }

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

// cleanMu makes the cleaning of a copy made before 0.6.11 one step, so two
// loads of it never walk it at once.
var cleanMu sync.Mutex

// oldGit says whether s is a copy or an overlay made before 0.6.11 (no
// NoGitBelow), which may hold a .git file or link below its top that names
// the person's repo.
func (s *Space) oldGit() bool {
	return (s.Backend == Copy || s.Backend == Overlay) && !s.NoGitBelow
}

// leaveOutOldGit cleans a copy made before 0.6.11, once, when it is loaded
// (Load), to the rule every copy made since holds: every .git below a top
// goes from the work, whatever it holds (its rules kept first, as a new copy
// keeps them; a .git folder moved into the copy's state, oldNestedGit, so a
// turn's commits there are not lost), and each top's .git, a clone of the person's, is replaced by a repo of the
// copy's own built from it (standalone.go), the copy's commits and branches
// kept. An overlay is cleaned through its mount (overlayCleanOld). Then s is
// marked. A git worktree is the person's repo's by design and is not a copy.
func (s *Space) leaveOutOldGit(ctx context.Context) error {
	switch s.Backend {
	case Copy:
		if err := leaveOutGitBelow(ctx, s.Root, s.Root, s.placeNames(), s.nestedGitDir, s.oldNestedGit()); err != nil {
			return err
		}
		for _, top := range s.tops() {
			if exists(s.oldTopGit(top)) {
				continue // done by a run that stopped at a later top
			}
			if err := rebuildOwnTop(ctx, top, s.gitScratch(), s.oldTopGit(top)); err != nil {
				return err
			}
		}
	case Overlay:
		if err := overlayCleanOld(ctx, s); err != nil {
			return err
		}
	default:
		return nil
	}
	s.NoGitBelow = true
	return s.save()
}
