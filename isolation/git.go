package isolation

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// This file is what is left of the git worktree method, retired in 0.6.12:
// the removal of a worktree an older version made. A local copy runs git
// against its own private repo (gitshadow.go); that is not this.
//
// A workspace whose copy is such a worktree (a space whose Backend is
// RetiredGit) is still loaded, so control can apply the changes its turns
// recorded (they are in control's blob store, not in the worktree) and close
// it. No turn runs in it again (Retired), and no copy is made from it: a
// worktree's .git leads into the person's repo, which no copy may hold.

// RetiredGit is the Backend of a space made by the git worktree method,
// which retired in 0.6.12. No backend of that name is registered.
const RetiredGit = "git"

// Retired says s was made by a method AgentBus no longer runs turns in.
func Retired(s *Space) bool { return s.Backend == RetiredGit }

// ErrRetired: a turn, a discard, an update or a new workspace asked for a
// copy made by the git worktree method. Its changes can still be applied,
// and it can be closed.
var ErrRetired = errors.New("this workspace's copy is a git worktree, which AgentBus no longer runs turns in; apply its changes, close it, and start a new session")

// closeRetiredGit removes a worktree the git method made, as Close does for
// a space of a registered backend.
func closeRetiredGit(s *Space) error {
	if s.Root != filepath.Join(s.Workdir, s.ID) {
		return ErrOutside
	}
	return retireWorktree(s)
}

// retireWorktree removes s's worktree as retire removes a copy: the record
// and the worktree move aside, the record first, and a worktree that cannot
// be moved keeps its record, whole (remove.go). Git's own entry for it goes
// after, by prune, once the folder is gone. A worktree git locked (a stopped
// `git worktree add` leaves "initializing") is unlocked first: prune and add
// both refuse a locked one, even with its folder gone. Unlock finds it by
// its path either way (measured on git 2.37.1).
func retireWorktree(s *Space) error {
	_, _ = git(s.Repo, "worktree", "unlock", s.Root)
	if err := retireWithFiles(s); err != nil {
		return err
	}
	_, err := git(s.Repo, "worktree", "prune")
	return err
}

// git runs git in dir with args, and answers its stdout, or an error with
// the start of git's own words.
func git(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if len(msg) > 500 {
			msg = msg[:500]
		}
		if msg == "" {
			msg = "git failed"
		}
		return out.Bytes(), errors.New(msg)
	}
	return out.Bytes(), nil
}

// RemoveWorktree removes a worktree the runner made before the backends kept
// a record, with whatever is in it. dir is the worktree, or a folder inside
// it: a runner makes each worktree one level under workdir, so that level is
// the worktree. It refuses a folder outside workdir: a runner removes only
// its own.
func RemoveWorktree(workdir, repo, dir string) error {
	rel, err := filepath.Rel(workdir, dir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return errors.New("the worktree is not under this runner's workdir")
	}
	top, _, _ := strings.Cut(rel, string(filepath.Separator))
	dir = filepath.Join(workdir, top)
	// A worktree git locked is unlocked first: remove and prune refuse it.
	_, _ = git(repo, "worktree", "unlock", dir)
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		_, _ = git(repo, "worktree", "prune")
		return nil
	}
	_, err = git(repo, "worktree", "remove", "--force", dir)
	return err
}
