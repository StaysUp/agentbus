package isolation

import (
	"context"
	"os/exec"
	"sync/atomic"
)

// privateGitProgram is the git the private repo runs (gitshadow.go,
// gitwork.go, nested.go): AgentBus's own, from its tools bundle, once the
// runner names it (UsePrivateGit), else "git" from PATH, as before. Only the
// private repo and its checkpoints run it. The git backend's own calls in
// the person's repository (git.go: the worktree, its status) run the
// person's git, and the agent's git in its wall is the agent's.
var privateGitProgram atomic.Pointer[privateGitTool]

type privateGitTool struct {
	program string
	env     []string
}

// UsePrivateGit has the private repo run program, with env added to its
// environment (the bundle's GIT_EXEC_PATH and the like; wall.Git). A runner
// calls it once, before it opens a copy.
func UsePrivateGit(program string, env []string) {
	privateGitProgram.Store(&privateGitTool{program: program, env: append([]string(nil), env...)})
}

// privateGit is the command that runs the private repo's git with args. Its
// caller sets its Env from sealedGitEnv, which carries the program's own
// variables.
func privateGit(ctx context.Context, args ...string) *exec.Cmd {
	program := "git"
	if t := privateGitProgram.Load(); t != nil {
		program = t.program
	}
	return exec.CommandContext(ctx, program, args...)
}

// privateGitEnv is the variables the private repo's git program needs of
// its own, none for the git on PATH.
func privateGitEnv() []string {
	if t := privateGitProgram.Load(); t != nil {
		return t.env
	}
	return nil
}
