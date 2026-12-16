package isolation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// No copy holds a .git taken from the person, at any depth, the top
// included (nestedgit.go). A clone's .git folder names the person's
// worktrees (worktrees/x/gitdir), remotes (a push from the copy would skip
// Review and Apply), hooks, and can link the person's objects. A worktree's
// or a submodule's .git file names the person's repo itself. So the top of
// every copy gets a repo of its own instead (standaloneGit), built from
// what the person's .git holds, and git, and a reviewer that reads a git
// diff, work there as in a clone:
//
//   - HEAD is the folder's: the same branch name, or the same commit when
//     detached. Every ref the folder's repo lists (branches, tags, remote
//     branches) is written into the new repo as it is now.
//   - The index is the folder's, so git status and git diff in the copy show
//     the person's uncommitted changes, then the turn's.
//   - Its objects are its own: the object store the copy's clone already made
//     of the person's .git, moved into place (no second copy), or, for a
//     worktree or a submodule whose objects live in the person's repo, a
//     clone of that store (clonefile on APFS, reflinks where the disk has
//     them, a plain copy otherwise). Never a link: no alternates file, no
//     commondir, no gitdir, no worktrees.
//   - Its config is new: git's own init, plus the few core settings that
//     change what git status reports (line endings, file modes, case) and
//     who a commit is by. No remote, hook, include, core.worktree or any other
//     setting of the person's is copied; the remote branches stay as refs, so
//     a diff against origin/main still works.
//   - info/exclude and info/attributes are copied, and a repo's own
//     core.excludesFile is copied into info/exclude, so git leaves out what
//     it leaves out in the person's folder.
//
// The new repo's .git is a folder: a checkpoint never holds it (isDotGit),
// so Apply never writes it into the person's folder.
//
// A repo whose objects live partly elsewhere (objects/info/alternates, or a
// link in its object store) gets no repo in the copy: its objects cannot be
// had without a link out. Nor does one git cannot read whole (a ref to a
// missing object, an extension the bundled git does not know). Not carried:
// the upstream of a branch (no remote), filters (each runs a program of the
// person's), stashes' history, reflogs, a merge or rebase in progress.

// standaloneGit gives the copy's folder dst, made from the folder src, a repo
// of its own at its top in place of whatever .git the copy holds there:
//
//   - a .git folder at dst (the clone of the person's, a snapshot's, or a
//     copy made before 0.6.11) is moved aside to tmp and the new repo built
//     from it, its object store moved in;
//   - else, where src's .git is a file (a worktree, a submodule), the new
//     repo is built from the repo it names, its objects cloned;
//   - a .git file or link at dst always goes.
//
// tmp is a folder of the copy's state on the same disk. A repo that cannot be
// built without a link out, or at all, leaves dst with no .git. Only a stop
// is an error. src may be dst (a copy cleaned in place).
func standaloneGit(ctx context.Context, src, dst, tmp string) error {
	out := filepath.Join(dst, ".git")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(out)
	switch {
	case err == nil && fi.IsDir():
		old, err := os.MkdirTemp(tmp, "oldgit-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(old)
		from := filepath.Join(old, "git")
		if err := os.Rename(out, from); err != nil {
			return err
		}
		// Moved in only from a repo that is all here: a commondir would name
		// another repo's store, which is never moved.
		return buildInto(ctx, src, from, commonDir(from) == from, out, tmp)
	case err == nil:
		if err := os.Remove(out); err != nil {
			return err
		}
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	sfi, err := os.Lstat(filepath.Join(src, ".git"))
	if err != nil || !sfi.Mode().IsRegular() {
		return nil
	}
	return buildInto(ctx, src, gitDirOf(src), false, out, tmp)
}

// rebuildOwnTop replaces, in place, the .git folder at the top of a copy
// made before 0.6.11 (a clone of the person's) with a repo of the copy's own
// built from it (leaveOutOldGit), the copy's commits and branches kept. The
// old .git holds a turn's work, so it is never lost: its objects are cloned,
// not moved; it stays whole until the new repo is built; and the swap is two
// renames through a kept path under tmp, so a crash at any point leaves
// either repo whole, and the next call finishes or undoes the swap. The old
// repo is then kept at archive, out of the work: its reflogs and stashes
// are not carried into the new one. A repo
// that cannot be built (a link out, alternates, one git cannot read) is an
// error, and the old one stays: the copy is refused (ErrOldGit), never
// emptied. A .git file or link there goes.
func rebuildOwnTop(ctx context.Context, top, tmp, archive string) error {
	out := filepath.Join(top, ".git")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(top))
	kept := filepath.Join(tmp, "kept-"+hex.EncodeToString(sum[:8]))
	if exists(kept) {
		if !exists(out) {
			// Stopped between the two renames: the old repo goes back.
			if err := os.Rename(kept, out); err != nil {
				return err
			}
		} else {
			// Stopped after both: the new repo is in place, and the old one
			// is kept. Nothing more to do.
			return keepAside(ctx, kept, archive)
		}
	}
	fi, err := os.Lstat(out)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case !fi.IsDir():
		return os.Remove(out)
	}
	common := commonDir(out)
	if hasAlternates(filepath.Join(common, "objects")) {
		return errStandalone
	}
	scratch, err := os.MkdirTemp(tmp, "newgit-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	built := filepath.Join(scratch, ".git")
	if err := buildStandalone(ctx, top, out, common, built, false); err != nil {
		return gitOr(ctx, errStandalone)
	}
	if err := os.Rename(out, kept); err != nil {
		return err
	}
	if err := os.Rename(built, out); err != nil {
		if rerr := os.Rename(kept, out); rerr != nil {
			return rerr // kept stays, and the next call puts it back
		}
		return err
	}
	return keepAside(ctx, kept, archive)
}

// buildInto builds the repo at out from the git folder gitDir, of the work
// tree src, in a scratch folder under tmp, then puts it in place. move says
// gitDir's object store is the copy's own and is moved, not cloned. Any
// failure but a stop leaves no repo at out.
func buildInto(ctx context.Context, src, gitDir string, move bool, out, tmp string) error {
	if gi, err := os.Stat(gitDir); gitDir == "" || err != nil || !gi.IsDir() {
		return nil
	}
	common := commonDir(gitDir)
	if hasAlternates(filepath.Join(common, "objects")) {
		return nil
	}
	scratch, err := os.MkdirTemp(tmp, "newgit-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	built := filepath.Join(scratch, ".git")
	if err := buildStandalone(ctx, src, gitDir, common, built, move); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	return os.Rename(built, out)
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

func buildStandalone(ctx context.Context, src, gitDir, common, out string, move bool) error {
	objDir := "" // where gitDir's objects are once moved into out
	// git reads the person's repo only: for-each-ref, symbolic-ref and
	// rev-parse write nothing, and the sealed environment reads no user or
	// system config.
	read := func(args ...string) ([]byte, int, error) {
		cmd := privateGit(ctx, append([]string{"--git-dir=" + gitDir}, args...)...)
		cmd.Dir = gitDir
		// A partial clone's missing object is never fetched into the person's repo.
		cmd.Env = append(sealedGitEnv(), "GIT_NO_LAZY_FETCH=1")
		if objDir != "" {
			cmd.Env = append(cmd.Env, "GIT_OBJECT_DIRECTORY="+objDir)
		}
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
	// Named by --git-dir, as every git AgentBus runs is: the same repo a plain
	// init there makes, no core.worktree written.
	init := privateGit(ctx, "--git-dir="+out, "--work-tree="+filepath.Dir(out), "init", "-q", "--template=", "--object-format="+format)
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
	if move {
		// The copy's own store (its clone of the person's): moved, so the
		// copy holds one copy of the objects, and no file is written again.
		if err := os.Rename(filepath.Join(common, "objects"), filepath.Join(out, "objects")); err != nil {
			return errStandalone
		}
		objDir = filepath.Join(out, "objects")
	} else if _, unlisted, err := cloneTree(ctx, filepath.Join(common, "objects"), filepath.Join(out, "objects")); err != nil {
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
