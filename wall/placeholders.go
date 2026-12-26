package wall

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// protected are the names srt 0.0.83 lets no turn write in the folder it
// starts in (sandbox-utils.js, DANGEROUS_FILES and getDangerousDirectories).
// On Linux a name the folder does not have is there all the same inside the
// wall: bwrap covers only a path that exists, so it makes one and mounts
// /dev/null on it (anthropic-experimental/sandbox-runtime#740).
var protected = []string{
	".bash_profile", ".bashrc", ".claude/agents", ".claude/commands", ".gitconfig", ".gitmodules",
	".idea", ".mcp.json", ".profile", ".ripgreprc", ".vscode", ".zprofile", ".zshrc",
}

// placeholders are the names in dir that the wall put there, never a file or
// folder of the project's own: the protected names that are devices, and
// .claude where the project has none. That one is an empty folder mounted
// read-only for the two names in it, which "git stash -u" tries to remove.
// Nothing the turn makes is missed: it cannot write there.
func placeholders(dir string) []string {
	var found []string
	for _, name := range protected {
		if fi, err := os.Lstat(filepath.Join(dir, name)); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
			found = append(found, name)
		}
	}
	claude := filepath.Join(dir, ".claude")
	if inside, err := os.ReadDir(claude); err == nil && len(inside) == 0 && errors.Is(unix.Access(claude, unix.W_OK), unix.EROFS) {
		found = append(found, ".claude")
	}
	return found
}

// escape makes a path a rule that matches it alone.
var escape = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)

// ignoreInGit is env with names, in the folder dir, ignored by git: git
// cannot add a device, so "git add -A" failed in every turn on Linux and
// staged nothing. It is one more setting in GIT_CONFIG_PARAMETERS, where srt
// puts its own for the proxy, so nothing in the person's folder or config
// changes, and it counts for dir's repo alone (includeIf): another repo the
// command works in may have a .vscode of its own. It is not in
// GIT_CONFIG_COUNT and its keys: an agent that keeps every *KEY* variable
// from its commands (codex can) would leave the count alone, and with that
// every git command fails.
//
// The setting is core.excludesFile, which holds one file, so that file
// starts with the rules of the person's own. A .gitignore that takes one of
// the names back (!.vscode) still wins, as it does over any excludesFile. A
// name that git tracks as a file, and the person has deleted since, is not
// ignored either: git ignores only what it does not track.
//
// Where anything is missing (no repo, no git, no temp folder of the turn's)
// env stays as it is and the turn starts as before.
func ignoreInGit(env []string, dir string, names []string) []string {
	tmp := lookup(env, "TMPDIR")
	if len(names) == 0 || tmp == "" {
		return env
	}
	out, err := askGit(env, dir, "rev-parse", "--absolute-git-dir", "--show-toplevel")
	gitDir, top, ok := strings.Cut(out, "\n")
	// A * or ? in the path would make the includeIf a pattern, a quote or a =
	// would end its name early, and a line break is one git's answer cannot be
	// split at.
	if err != nil || !ok || top == "" || strings.ContainsAny(gitDir, `*?[\'=`) || strings.Contains(top, "\n") {
		return env
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return env
	}
	under, err := filepath.Rel(top, real)
	// A line break in the folder's name would make one rule two.
	if err != nil || under == ".." || strings.HasPrefix(under, "../") || strings.Contains(under, "\n") {
		return env
	}
	rules, ok := ownExcludes(env, dir, top)
	if !ok {
		return env
	}
	if rules != "" && !strings.HasSuffix(rules, "\n") {
		rules += "\n"
	}
	for _, name := range names {
		rules += "/" + escape.Replace(filepath.Join(under, name)) + "\n"
	}
	own, err := os.MkdirTemp(tmp, "agentbus-git-")
	if err != nil || strings.ContainsAny(own, "'\"\\\n") {
		return env
	}
	excludes, config := filepath.Join(own, "ignore"), filepath.Join(own, "config")
	if os.WriteFile(excludes, []byte(rules), 0o600) != nil ||
		os.WriteFile(config, []byte("[core]\n\texcludesFile = \""+excludes+"\"\n"), 0o600) != nil {
		return env
	}
	set := "'includeIf.gitdir:" + gitDir + ".path=" + config + "'"
	if before := lookup(env, "GIT_CONFIG_PARAMETERS"); before != "" {
		set = before + " " + set
	}
	return append(without(env, "GIT_CONFIG_PARAMETERS"), "GIT_CONFIG_PARAMETERS="+set)
}

// ownExcludes are the rules git reads from the person's core.excludesFile in
// dir, or from git's default for it, "" when there is no such file. It is
// false when they cannot be read, so they are never dropped unsaid.
func ownExcludes(env []string, dir, top string) (string, bool) {
	file, err := askGit(env, dir, "config", "--type=path", "--get", "core.excludesFile")
	var exit *exec.ExitError
	switch {
	case err == nil && file == "":
		return "", true
	case err == nil && !filepath.IsAbs(file):
		file = filepath.Join(top, file)
	case errors.As(err, &exit) && exit.ExitCode() == 1: // not set
		config := lookup(env, "XDG_CONFIG_HOME")
		if config == "" {
			config = filepath.Join(lookup(env, "HOME"), ".config")
		}
		file = filepath.Join(config, "git", "ignore")
	case err != nil:
		return "", false
	}
	// Reading a pipe or another device could hold the turn's start up for good.
	fi, err := os.Stat(file)
	switch {
	case errors.Is(err, os.ErrNotExist), file == os.DevNull:
		return "", true
	case err != nil || !fi.Mode().IsRegular():
		return "", false
	}
	b, err := os.ReadFile(file)
	return string(b), err == nil
}

// askGit is git's answer in dir, without its last line break.
func askGit(env []string, dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = dir, env
	out, err := cmd.Output()
	return strings.TrimSuffix(string(out), "\n"), err
}

// lookup is the variable's value in env, "" when it is not set.
func lookup(env []string, name string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return ""
}

// without is env with the variable left out.
func without(env []string, name string) []string {
	out := make([]string, 0, len(env)+3)
	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			out = append(out, kv)
		}
	}
	return out
}
