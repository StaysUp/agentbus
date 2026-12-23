package workspace

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// A file's diff and its line counts are git's own: the runner side runs the
// git of AgentBus's tools bundle on the two sides of each file (git diff
// --no-index), and keeps what it prints. AgentBus ships no diff algorithm
// of its own, so its numbers and its text never disagree with git's.
//
// Only the folder and runner sides call this: control never starts a
// program (cmd/agentbus/layers_test.go, TestControlTouchesNoFolder).

// Limits of the per-file diffs a checkpoint diff, or an apply's preview,
// carries.
const (
	// MaxFileDiff bounds one side of a file that gets a diff.
	MaxFileDiff = 256 << 10
	// MaxFileDiffs bounds every file's diff together: the 1 MiB of diffs a
	// turn's turn.changed holds.
	MaxFileDiffs = 1 << 20
)

// DiffsNoGit is why no file has a diff when the runner has no git to make
// them with: a build with no tools bundle beside it, and no git on PATH.
// Fixed wording: it is shown as is.
const DiffsNoGit = "no diffs or line counts: this runner has no git to make them with (a build without AgentBus's tools bundle, and no git on PATH)"

// ErrNoGit: there is no git to make a diff with. The file is left with no
// diff and no counts, and DiffsNoGit says why.
var ErrNoGit = errors.New("workspace: no git to make a diff with")

// errDiff: git ran and failed, or printed what a diff never is. Its own
// words are left out: they name paths.
var errDiff = errors.New("workspace: git diff failed")

// maxDiffTime bounds one git diff. Two sides of at most MaxFileDiff take
// git well under a second; past this, a git that hangs is stopped, and the
// file is left with no diff.
const maxDiffTime = 30 * time.Second

type diffGit struct {
	program string
	env     []string
}

var diffProgram atomic.Pointer[diffGit]

// UseDiffGit has every diff run program, with env added to its environment
// (the bundle's GIT_EXEC_PATH; wall.Git). A runner calls it once, before it
// makes a diff. Without it, the git on PATH, when there is one.
func UseDiffGit(program string, env []string) {
	diffProgram.Store(&diffGit{program: program, env: append([]string(nil), env...)})
}

// diffGitCmd is the git to run, or ok false when there is none.
func diffGitCmd() (program string, env []string, ok bool) {
	if g := diffProgram.Load(); g != nil {
		return g.program, g.env, true
	}
	p, err := exec.LookPath("git")
	if err != nil {
		return "", nil, false
	}
	return p, nil, true
}

// diffEnv is the environment git diff runs with: nothing of the person's
// or the system's git configuration (an external diff driver, a textconv,
// a diff.algorithm, colour), no inherited GIT_* variable, and no repository
// found from where it runs.
func diffEnv(home string, own []string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GIT_") || strings.HasPrefix(kv, "HOME=") || strings.HasPrefix(kv, "XDG_CONFIG_HOME=") {
			continue
		}
		env = append(env, kv)
	}
	return append(append(env,
		"HOME="+home,
		"XDG_CONFIG_HOME="+home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
		// The scratch folder's parent: git never looks above it for a
		// repository whose config or attributes it would read.
		"GIT_CEILING_DIRECTORIES="+filepath.Dir(home),
	), own...)
}

// Diff names: one side of every diff git is given, in a scratch folder of
// its own, so no name of the person's file reaches git's command line or
// its output.
const (
	diffOld = "a"
	diffNew = "b"
)

// UnifiedCount is git's unified diff of path from a to b, with three lines
// of context, and how many lines it adds and removes, as git diff
// --numstat counts them. change is added, modified or deleted: an added
// file's diff is from /dev/null, a deleted one's to it. Both sides must be
// text (the caller checks). ErrNoGit when there is no git; ctx stops it.
func UnifiedCount(ctx context.Context, path string, a, b []byte, change string) (diff string, added, removed int, err error) {
	program, own, ok := diffGitCmd()
	if !ok {
		return "", 0, 0, ErrNoGit
	}
	ctx, cancel := context.WithTimeout(ctx, maxDiffTime)
	defer cancel()
	tmp, err := os.MkdirTemp("", "agentbus-diff-")
	if err != nil {
		return "", 0, 0, errDiff
	}
	defer os.RemoveAll(tmp)
	home := filepath.Join(tmp, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		return "", 0, 0, errDiff
	}
	if err := os.WriteFile(filepath.Join(tmp, diffOld), a, 0o600); err != nil {
		return "", 0, 0, errDiff
	}
	if err := os.WriteFile(filepath.Join(tmp, diffNew), b, 0o600); err != nil {
		return "", 0, 0, errDiff
	}
	cmd := exec.CommandContext(ctx, program,
		// core.quotepath off and -z: no name is quoted or escaped.
		"-c", "core.quotepath=false",
		"diff", "--no-index", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames",
		"--diff-algorithm=myers", "--unified=3", "--numstat", "--patch", "-z",
		"--", diffOld, diffNew)
	cmd.Dir = tmp
	cmd.Env = diffEnv(home, own)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return "", 0, 0, ErrNoGit
		}
		// 1 is "they differ", as diff's own exit says.
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			if ctx.Err() != nil {
				return "", 0, 0, ctx.Err()
			}
			return "", 0, 0, errDiff
		}
	}
	if out.Len() == 0 {
		if !bytes.Equal(a, b) {
			return "", 0, 0, errDiff // two sides that differ always print a diff
		}
		return "", 0, 0, nil
	}
	added, removed, patch, ok := parseNumstatPatch(out.Bytes())
	if !ok {
		return "", 0, 0, errDiff
	}
	return headed(path, change, patch), added, removed, nil
}

// parseNumstatPatch splits what git diff --numstat --patch -z prints for
// one pair of files: "<added>\t<removed>\t\0a\0b\0", then a NUL, then the
// patch. A binary pair counts "-": not ok, as the caller gives only text.
func parseNumstatPatch(out []byte) (added, removed int, patch []byte, ok bool) {
	tab := bytes.IndexByte(out, '\t')
	if tab < 0 {
		return 0, 0, nil, false
	}
	tab2 := bytes.IndexByte(out[tab+1:], '\t')
	if tab2 < 0 {
		return 0, 0, nil, false
	}
	tab2 += tab + 1
	var err1, err2 error
	added, err1 = strconv.Atoi(string(out[:tab]))
	removed, err2 = strconv.Atoi(string(out[tab+1 : tab2]))
	if err1 != nil || err2 != nil {
		return 0, 0, nil, false
	}
	// Past the counts: an empty name, the two names, each NUL ended, then
	// the NUL that ends the numstat part.
	rest := out[tab2+1:]
	for range 4 {
		i := bytes.IndexByte(rest, 0)
		if i < 0 {
			return 0, 0, nil, false
		}
		rest = rest[i+1:]
	}
	return added, removed, rest, true
}

// headed is git's patch with AgentBus's header: "--- a/path" and "+++
// b/path" (or /dev/null), then git's hunks as they are. git's own lines
// before the first hunk name the scratch files, never the person's.
func headed(path, change string, patch []byte) string {
	at := bytes.Index(patch, []byte("\n@@ "))
	if at < 0 {
		return ""
	}
	from, to := "a/"+path, "b/"+path
	if change == "added" {
		from = "/dev/null"
	}
	if change == "deleted" {
		to = "/dev/null"
	}
	return "--- " + from + "\n+++ " + to + "\n" + string(patch[at+1:])
}
