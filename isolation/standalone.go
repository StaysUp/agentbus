package isolation

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// A folder whose .git is a file (a linked worktree's "gitdir:
// <repo>/.git/worktrees/<name>", or a submodule's "gitdir:
// ../.git/modules/<name>") names the person's own repo. The copy never keeps
// that file: git in the copy would write through it into the person's repo.
// In its place the copy gets a repo of its own (standaloneGit), so git,
// and a reviewer that reads a git diff, work there as in a copy of a clone:
//
//   - HEAD is the folder's: the same branch name, or the same commit when
//     detached. Every ref the folder's repo lists (branches, tags, remote
//     branches) is written into the new repo as it is now.
//   - The index is the folder's, so git status and git diff in the copy show
//     the person's uncommitted changes, then the turn's.
//   - Its objects are a clone of the repo's object store (clonefile on APFS,
//     reflinks where the disk has them, a plain copy otherwise), never a
//     link to it: no alternates file, no commondir, no gitdir.
//   - Its config is new: git's own init, plus the few core settings that
//     change what git status reports (line endings, file modes, case). No
//     remote, hook, include, core.worktree or any other setting of the
//     person's is copied. A remote can be a path to the person's repo, and a
//     push from the copy would skip Review and Apply; the remote branches stay
//     as refs, so a diff against origin/main still works.
//   - info/exclude and info/attributes are copied, and a repo's own
//     core.excludesFile is copied into info/exclude, so git leaves out what
//     it leaves out in the person's folder.
//
// The new repo's .git is a folder, as a clone's is: a checkpoint never holds
// it (isDotGit), so Apply never writes it into the person's folder.
//
// A repo whose objects live partly elsewhere (objects/info/alternates, or a
// link in its object store) gets no repo in the copy, as before: its objects
// cannot be had without a link out. Nor does one git cannot read whole (a ref
// to a missing object, an extension the bundled git does not know). Not
// carried: the upstream of a branch (no remote), filters (each runs a
// program of the person's), stashes' history, a merge or rebase in progress.

// standaloneGit makes, in the copy's folder dst, a repo of its own built
// from the repo the .git file at the top of the person's folder src names,
// then the same for each submodule of it that has a .git file in the copy
// (standaloneSubmodules). A folder whose .git is not a file gets nothing. One
// whose repo cannot be built without a link out, or at all, gets no repo, as
// before this was built: its .git file goes all the same. Only a stop is an
// error.
//
// deep says the backend leaves a .git out of its record at every depth, as
// the copy backend does (isDotGit). One that leaves out only the top .git
// (the overlay) gets no repo built in a submodule: its folder would be
// recorded as the work, and Apply would write it into the person's folder. A
// submodule's .git file goes there all the same, so git never follows it out.
func standaloneGit(ctx context.Context, src, dst string, deep bool) error {
	out := filepath.Join(dst, ".git")
	if fi, err := os.Lstat(out); err == nil && fi.IsDir() {
		return nil
	}
	if err := os.Remove(out); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	fi, err := os.Lstat(filepath.Join(src, ".git"))
	if err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	gitDir := gitDirOf(src)
	if gi, err := os.Stat(gitDir); gitDir == "" || err != nil || !gi.IsDir() {
		return nil
	}
	common := commonDir(gitDir)
	if hasAlternates(filepath.Join(common, "objects")) {
		return nil
	}
	if err := buildStandalone(ctx, src, gitDir, common, out); err != nil {
		os.RemoveAll(out)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	if err := standaloneSubmodules(ctx, src, dst, deep); err != nil {
		// A submodule's .git file left where git follows it is a path out:
		// the copy gets no repo, as when it could not be built.
		os.RemoveAll(out)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return nil
}

// standaloneSubmodules gives each submodule of the copy's repo at dst (a
// gitlink in its index) whose folder in the copy holds a .git file a repo of
// its own, from the same folder of the person's src. git status at dst reads
// into each one, so a .git file left there would be a path git follows out
// of the copy (a worktree's submodule names ../../main/.git/worktrees/...).
func standaloneSubmodules(ctx context.Context, src, dst string, deep bool) error {
	cmd := privateGit(ctx, "--git-dir="+filepath.Join(dst, ".git"), "--work-tree="+dst, "ls-files", "--stage", "-z")
	cmd.Dir = dst
	cmd.Env = sealedGitEnv()
	b, err := cmd.Output()
	if err != nil {
		return gitOr(ctx, errStandalone)
	}
	for _, e := range strings.Split(string(b), "\x00") {
		meta, p, ok := strings.Cut(e, "\t")
		if !ok || !strings.HasPrefix(meta, "160000 ") || !filepath.IsLocal(p) {
			continue
		}
		rel := filepath.FromSlash(p)
		if !plainDirs(dst, rel) {
			continue
		}
		if fi, err := os.Lstat(filepath.Join(dst, rel, ".git")); err != nil || fi.IsDir() {
			continue // not checked out, or a repo of its own already
		}
		if !deep || !plainDirs(src, rel) {
			// No repo to build here: the .git file goes.
			if err := os.Remove(filepath.Join(dst, rel, ".git")); err != nil {
				return err
			}
			continue
		}
		if err := standaloneGit(ctx, filepath.Join(src, rel), filepath.Join(dst, rel), true); err != nil {
			return err
		}
	}
	return nil
}

// plainDirs says whether root/rel is a folder reached through folders only,
// never a link, so nothing done there lands outside root.
func plainDirs(root, rel string) bool {
	p := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		p = filepath.Join(p, part)
		fi, err := os.Lstat(p)
		if err != nil || !fi.IsDir() {
			return false
		}
	}
	return true
}

// noLinks says whether the tree at dir holds folders and files only: no link,
// itself included, so a clone of an object store is the store's bytes, never
// a way into it.
func noLinks(dir string) bool {
	ok := true
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			ok = false
			return filepath.SkipAll
		}
		return nil
	})
	return err == nil && ok
}

// hasAlternates says whether the object store objects borrows objects from
// another store.
func hasAlternates(objects string) bool {
	for _, f := range []string{"alternates", "http-alternates"} {
		if b, err := os.ReadFile(filepath.Join(objects, "info", f)); err == nil && len(bytes.TrimSpace(b)) > 0 {
			return true
		}
	}
	return false
}

func buildStandalone(ctx context.Context, src, gitDir, common, out string) error {
	// git reads the person's repo only: for-each-ref, symbolic-ref and
	// rev-parse write nothing, and the sealed environment reads no user or
	// system config.
	read := func(args ...string) ([]byte, int, error) {
		cmd := privateGit(ctx, append([]string{"--git-dir=" + gitDir}, args...)...)
		cmd.Dir = gitDir
		// A partial clone's missing object is never fetched into the person's repo.
		cmd.Env = append(sealedGitEnv(), "GIT_NO_LAZY_FETCH=1")
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		err := cmd.Run()
		if ctx.Err() != nil {
			return nil, -1, ctx.Err()
		}
		// 1 is git's "no such" (an unset key, HEAD not a symbolic ref); any
		// other failure is one.
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return stdout.Bytes(), 1, nil
		}
		if err != nil {
			return nil, -1, errStandalone
		}
		return stdout.Bytes(), 0, nil
	}
	write := func(stdin string, args ...string) error {
		cmd := privateGit(ctx, append([]string{"--git-dir=" + out}, args...)...)
		cmd.Dir = out
		cmd.Env = sealedGitEnv()
		if stdin != "" {
			cmd.Stdin = strings.NewReader(stdin)
		}
		if err := cmd.Run(); err != nil {
			return gitOr(ctx, errStandalone)
		}
		return nil
	}
	config := filepath.Join(common, "config")
	format := "sha1"
	if b, code, err := read("config", "--file", config, "--get", "extensions.objectformat"); err != nil {
		return err
	} else if code == 0 && strings.TrimSpace(string(b)) != "" {
		format = strings.ToLower(strings.TrimSpace(string(b)))
	}
	// An empty template: no hooks, no description, no info/exclude of git's.
	init := privateGit(ctx, "init", "-q", "--template=", "--object-format="+format, filepath.Dir(out))
	init.Dir = filepath.Dir(out)
	init.Env = sealedGitEnv()
	if err := init.Run(); err != nil {
		return gitOr(ctx, errStandalone)
	}
	// The settings that change what git status says, and who a commit is by,
	// as git reads them for the folder: a worktree's own config.worktree over
	// the repo's config. Each is a word or a number, never a path or a program.
	for _, k := range []string{"core.autocrlf", "core.eol", "core.safecrlf", "core.filemode", "core.symlinks",
		"core.ignorecase", "core.precomposeunicode", "core.checkstat", "core.trustctime", "user.name", "user.email"} {
		b, code, err := read("config", "--get", k)
		if err != nil {
			return err
		}
		if code == 0 {
			if err := write("", "config", k, strings.TrimSpace(string(b))); err != nil {
				return err
			}
		}
	}
	// The objects: a clone of the store, never a link to it.
	if err := os.RemoveAll(filepath.Join(out, "objects")); err != nil {
		return err
	}
	if _, unlisted, err := cloneTree(ctx, filepath.Join(common, "objects"), filepath.Join(out, "objects")); err != nil {
		return err
	} else if len(unlisted) > 0 {
		return errStandalone
	}
	// A link in the store (objects or objects/pack moved to another disk,
	// git-new-workdir) is cloned as a link, and git in the copy would read and
	// write the person's objects through it. What was cloned is checked, so a
	// link made after a check of the person's store cannot pass.
	if !noLinks(filepath.Join(out, "objects")) {
		return errStandalone
	}
	if b, err := os.ReadFile(filepath.Join(common, "shallow")); err == nil {
		if err := os.WriteFile(filepath.Join(out, "shallow"), b, 0o644); err != nil {
			return err
		}
	}
	// Every ref, as the folder's repo answers it, then the symbolic ones
	// (origin/HEAD) as symbolic, then HEAD.
	refs, code, err := read("for-each-ref", "--format=%(refname) %(objectname) %(symref)")
	if err != nil {
		return err
	}
	if code != 0 {
		return errStandalone
	}
	var plain strings.Builder
	var symbolic [][2]string
	for _, l := range strings.Split(strings.TrimSpace(string(refs)), "\n") {
		f := strings.Fields(l)
		switch {
		case len(f) == 3:
			symbolic = append(symbolic, [2]string{f[0], f[2]})
		case len(f) == 2:
			plain.WriteString("update " + f[0] + " " + f[1] + "\n")
		}
	}
	if plain.Len() > 0 {
		if err := write(plain.String(), "update-ref", "--stdin"); err != nil {
			return err
		}
	}
	for _, r := range symbolic {
		if err := write("", "symbolic-ref", r[0], r[1]); err != nil {
			return err
		}
	}
	if b, code, err := read("symbolic-ref", "-q", "HEAD"); err != nil {
		return err
	} else if code == 0 {
		if err := write("", "symbolic-ref", "HEAD", strings.TrimSpace(string(b))); err != nil {
			return err
		}
	} else if b, code, err := read("rev-parse", "-q", "--verify", "HEAD^{commit}"); err != nil {
		return err
	} else if code == 0 {
		if err := write("", "update-ref", "--no-deref", "HEAD", strings.TrimSpace(string(b))); err != nil {
			return err
		}
	}
	// The index, a split index's shared part with it.
	if err := copyIndex(filepath.Join(gitDir, "index"), filepath.Join(out, "index")); err != nil {
		return err
	}
	shared, _ := filepath.Glob(filepath.Join(gitDir, "sharedindex.*"))
	for _, f := range shared {
		if err := copyIndex(f, filepath.Join(out, filepath.Base(f))); err != nil {
			return err
		}
	}
	return standaloneRules(ctx, read, write, src, common, out)
}

// standaloneRules copies what the person's repo leaves out and how it reads
// files: info/attributes, and info/exclude after the repo's own
// core.excludesFile, as git reads them, its lines first, since info/exclude's
// win. A repo that sets core.excludesFile reads no user's file: the copy's
// repo sets it to "" for the same answer.
func standaloneRules(ctx context.Context, read func(...string) ([]byte, int, error), write func(string, ...string) error,
	src, common, out string) error {
	if err := os.MkdirAll(filepath.Join(out, "info"), 0o755); err != nil {
		return err
	}
	if b, err := os.ReadFile(filepath.Join(common, "info", "attributes")); err == nil {
		if err := os.WriteFile(filepath.Join(out, "info", "attributes"), b, 0o644); err != nil {
			return err
		}
	}
	var exclude []byte
	b, code, err := read("config", "--path", "--get", "core.excludesFile")
	if err != nil {
		return err
	}
	if code == 0 {
		if p := strings.TrimSpace(string(b)); p != "" {
			if !filepath.IsAbs(p) {
				p = filepath.Join(src, p) // as git reads it: from the work tree's top
			}
			if c, err := os.ReadFile(p); err == nil {
				exclude = append(append(exclude, c...), '\n')
			}
		}
		if err := write("", "config", "core.excludesFile", ""); err != nil {
			return err
		}
	}
	if c, err := os.ReadFile(filepath.Join(common, "info", "exclude")); err == nil {
		exclude = append(exclude, c...)
	}
	if len(exclude) > 0 {
		return os.WriteFile(filepath.Join(out, "info", "exclude"), exclude, 0o644)
	}
	return nil
}

// errStandalone: git could not build the copy's own repo.
var errStandalone = errors.New("isolation: the copy's own git repository could not be made from the folder's")
