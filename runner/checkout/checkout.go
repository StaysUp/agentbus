// Package checkout makes a private, one-commit checkout for one turn.
package checkout

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var objectID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// ErrCleanup can accompany a setup error, including context cancellation.
var ErrCleanup = errors.New("checkout: cannot remove private folder")

// New takes an ordinary local repository and a full commit id. The runner
// owns parent and keeps it out of the turn's reach. It gives the turn read
// access to dir alone and calls cleanup after the turn's processes stop.
func New(ctx context.Context, parent, repo, commit string) (dir string, cleanup func() error, err error) {
	return prepare(ctx, parent, repo, commit, nil)
}

// Project records possible instruction overrides from Git tree names alone.
// Never follow a project link or open a checkout's configuration on the host.
type Project struct {
	ConfigDir   string
	MayOverride bool
}

func (p *Project) New(ctx context.Context, parent, repo, commit string) (string, func() error, error) {
	return prepare(ctx, parent, repo, commit, p)
}

func prepare(ctx context.Context, parent, repo, commit string, project *Project) (dir string, cleanup func() error, err error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	if !objectID.MatchString(commit) || !filepath.IsAbs(repo) || !filepath.IsAbs(parent) {
		return "", nil, errors.New("checkout: need a local repository and a full commit id")
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return "", nil, errors.New("checkout: no private folder")
	}
	repo, err = filepath.EvalSymlinks(repo)
	if err != nil {
		return "", nil, errors.New("checkout: repository not found")
	}
	if rel, err := filepath.Rel(repo, parent); err == nil && filepath.IsLocal(rel) {
		return "", nil, errors.New("checkout: private folder inside repository")
	}
	// No gitdir file, symlink or persistent alternate pointing elsewhere.
	gitDir := filepath.Join(repo, ".git")
	objects := filepath.Join(gitDir, "objects")
	for _, path := range []string{gitDir, objects} {
		if info, err := os.Lstat(path); err != nil || !info.IsDir() {
			return "", nil, errors.New("checkout: need a repository with its own .git folder")
		}
	}
	if _, err := os.Lstat(filepath.Join(objects, "info", "alternates")); !errors.Is(err, os.ErrNotExist) {
		return "", nil, errors.New("checkout: need a repository with its own objects")
	}

	root, err := os.MkdirTemp(parent, "review-")
	if err != nil {
		return "", nil, errors.New("checkout: cannot create private folder")
	}
	err = materialize(ctx, root, objects, commit, project)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return finish(root, err, os.RemoveAll)
}

func finish(root string, err error, removeAll func(string) error) (string, func() error, error) {
	remove := func() error {
		if removeAll(root) != nil {
			return ErrCleanup
		}
		return nil
	}
	if err != nil {
		return "", nil, errors.Join(err, remove())
	}
	return root, remove, nil
}

func materialize(ctx context.Context, dir, objects, commit string, project *Project) error {
	// Run only in the new repository. Never load the source's config, hooks,
	// filters or replacement refs, or inherit any sign-in or git overrides.
	git := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull,
			"GIT_CONFIG_NOSYSTEM=1", "GIT_ATTR_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=",
		}
		return cmd
	}
	format := "sha1"
	if len(commit) == 64 {
		format = "sha256"
	}
	if git("init", "--template=", "--object-format="+format).Run() != nil {
		return errors.New("checkout: cannot initialize repository, check Git is installed")
	}

	// As in a depth-one clone, Git stops at this commit. Borrow the read-only
	// object store for these two commands alone. The pack holds the commit
	// and its tree, with no links back, no other refs and no network fetch.
	borrow := func(args ...string) *exec.Cmd {
		cmd := git(args...)
		cmd.Env = append(cmd.Env, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+strconv.Quote(objects))
		return cmd
	}
	kind, err := borrow("cat-file", "-t", commit).Output()
	if err != nil || strings.TrimSpace(string(kind)) != "commit" {
		return errors.New("checkout: commit not found in repository")
	}
	if os.WriteFile(filepath.Join(dir, ".git", "shallow"), []byte(commit+"\n"), 0o600) != nil {
		return errors.New("checkout: cannot set history boundary")
	}
	pack := borrow("pack-objects", "--revs", "--threads=1", ".git/objects/pack/pack")
	pack.Stdin = strings.NewReader(commit + "\n")
	if pack.Run() != nil || git("fsck", "--full", commit).Run() != nil {
		return errors.New("checkout: missing or invalid commit data")
	}
	if project != nil && project.ConfigDir != "" {
		project.MayOverride = projectConfig(git, commit, project.ConfigDir)
	}
	if git("-c", "core.logAllRefUpdates=false", "checkout", "--detach", commit).Run() != nil {
		return errors.New("checkout: cannot check out commit")
	}
	head, err := git("rev-parse", "--verify", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(head)) != commit || git("diff-index", "--quiet", "HEAD", "--").Run() != nil {
		return errors.New("checkout: cannot verify clean checkout")
	}
	return nil
}

// Check the two directory levels only. A link in place of the directory
// is a blob, not a tree: ls-tree fails and the person's settings win.
func projectConfig(git func(...string) *exec.Cmd, commit, dir string) bool {
	names, err := git("ls-tree", "-z", "--name-only", commit).Output()
	if err != nil {
		return true
	}
	for name := range strings.SplitSeq(string(names), "\x00") {
		if !strings.EqualFold(name, dir) {
			continue
		}
		children, err := git("ls-tree", "-z", "--name-only", commit+":"+name).Output()
		if err != nil {
			return true
		}
		for child := range strings.SplitSeq(string(children), "\x00") {
			if strings.EqualFold(child, "config.toml") {
				return true
			}
		}
	}
	return false
}
