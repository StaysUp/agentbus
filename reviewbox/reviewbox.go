// Package reviewbox starts a review in its own filesystem view on Linux.
// It applies only to reviews. The runner's loopback gateway stays reachable.
package reviewbox

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Spec names runner-owned, disjoint directories for one review. Source is
// the person's repository. Protected lists the runner's and control's
// private files and folders. Neither may overlap any mount.
type Spec struct {
	Source, Scratch string
	Read, Write     []string
	Protected       []string
}

// UnsupportedInstallMessage is the fixed refusal a runner can return to control.
const UnsupportedInstallMessage = "a review needs a standalone CLI or a system install with its runtime and packages, including system Node for npm"

// ErrUnsupportedInstall means the CLI would need files outside the review.
var ErrUnsupportedInstall = errors.New(UnsupportedInstallMessage)

var errLayout = errors.New("the review cannot be isolated with these folders")

// Wrap changes a prepared harness command in place, keeping its pipes, turn
// environment and cancellation. The caller must refuse the turn on error.
// If the kernel refuses a namespace or mount, bwrap never execs the harness.
func Wrap(cmd *exec.Cmd, s Spec) error {
	if runtime.GOOS != "linux" {
		return errors.New("reviewing a commit requires a Linux runner with bubblewrap")
	}
	box := bubblewrap()
	if box == "" {
		return errors.New("reviewing a commit requires bubblewrap on this runner")
	}
	return wrap(cmd, s, box)
}

// Never resolve the sandbox through a turn's PATH.
func bubblewrap() string {
	for _, path := range []string{"/usr/bin/bwrap", "/bin/bwrap", "/usr/local/bin/bwrap"} {
		if _, err := exec.LookPath(path); err == nil {
			return path
		}
	}
	return ""
}

// Only the system runtime, not /, /home, /run, /tmp or a whole /etc.
var system = []string{
	"/bin", "/lib", "/lib64", "/sbin", "/usr/bin", "/usr/lib", "/usr/lib64",
	"/usr/sbin", "/usr/share", "/usr/include", "/usr/local/bin", "/usr/local/lib", "/usr/local/go",
	"/etc/ld.so.cache", "/etc/hosts", "/etc/resolv.conf", "/etc/nsswitch.conf", "/etc/ssl/certs",
}

func holds(dir, path string) bool {
	return dir == path || strings.HasPrefix(path, dir+"/")
}

func overlaps(a, b string) bool {
	return holds(a, b) || holds(b, a)
}

func pseudo(path string) bool {
	return holds("/proc", path) || holds("/dev", path) || holds("/sys", path)
}

func directory(path string) bool {
	if !filepath.IsAbs(path) || path == "/" || pseudo(path) {
		return false
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || real != path {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func wrap(cmd *exec.Cmd, s Spec, box string) error {
	if cmd.Err != nil || len(cmd.Args) == 0 || cmd.Env == nil || len(cmd.ExtraFiles) != 0 ||
		!filepath.IsAbs(cmd.Path) || filepath.Clean(cmd.Path) != cmd.Path || !directory(s.Source) {
		return errLayout
	}
	binary, err := filepath.EvalSymlinks(cmd.Path)
	if err != nil || pseudo(cmd.Path) || pseudo(binary) {
		return errLayout
	}
	info, err := os.Stat(binary)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
		return errLayout
	}
	args := []string{box, "--die-with-parent", "--new-session", "--unshare-user", "--disable-userns",
		"--unshare-pid", "--unshare-ipc", "--unshare-uts", "--cap-drop", "ALL",
		"--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp"}
	dirs := append([]string{cmd.Dir}, s.Read...)
	read := len(dirs)
	dirs = append(dirs, s.Scratch)
	dirs = append(dirs, s.Write...)
	for i, dir := range dirs {
		if !directory(dir) || dir == "/tmp" || holds(dir, cmd.Path) || holds(dir, binary) {
			return errLayout
		}
		for _, other := range dirs[:i] {
			if overlaps(other, dir) {
				return errLayout
			}
		}
	}
	visible := append([]string{cmd.Path, binary}, dirs...)
	visible = append(visible, system...)
	for _, hidden := range append([]string{s.Source}, s.Protected...) {
		if !filepath.IsAbs(hidden) || hidden == "/" || filepath.Clean(hidden) != hidden {
			return errLayout
		}
		for _, path := range visible {
			if overlaps(path, hidden) {
				return errLayout
			}
		}
	}
	if err := checkInstall(cmd, binary); err != nil {
		return err
	}
	for _, path := range system {
		for _, dir := range dirs {
			if overlaps(path, dir) {
				return errLayout
			}
		}
		args = append(args, "--ro-bind-try", path, path)
	}
	// A user's CLI can be a symlink outside the system paths. Give it its
	// executable under the same name, never its install folder or home.
	inSystem, targetInSystem := systemPath(cmd.Path), systemPath(binary)
	switch {
	case !inSystem && targetInSystem:
		// Keep package-relative imports working through a private bin link.
		args = append(args, "--symlink", binary, cmd.Path)
	case !inSystem:
		args = append(args, "--ro-bind", binary, cmd.Path)
	case !targetInSystem:
		args = append(args, "--ro-bind", binary, binary)
	}
	for i, dir := range dirs {
		mode := "--bind"
		if i < read {
			mode = "--ro-bind"
		}
		args = append(args, mode, dir, dir)
	}
	args = append(args, "--remount-ro", "/", "--chdir", cmd.Dir, "--", cmd.Path)
	cmd.Path, cmd.Dir, cmd.Args = box, "/", append(args, cmd.Args[1:]...)
	// The loader runs before bwrap constructs the filesystem view.
	env := make([]string, 0, len(cmd.Env))
	for _, pair := range cmd.Env {
		if !strings.HasPrefix(pair, "LD_") {
			env = append(env, pair)
		}
	}
	cmd.Env = env
	return nil
}

// A script needs its interpreter inside the review. In particular, npm's
// launcher also imports files relative to the installed package. Never
// mount a user's PATH or package tree to make a launcher work.
func checkInstall(cmd *exec.Cmd, binary string) error {
	f, err := os.Open(binary)
	if err != nil {
		return ErrUnsupportedInstall
	}
	defer f.Close()
	var header [256]byte // Linux shebang limit.
	n, err := f.Read(header[:])
	if err != nil {
		return ErrUnsupportedInstall
	}
	line, _, _ := strings.Cut(string(header[:n]), "\n")
	if !strings.HasPrefix(line, "#!") {
		return nil
	}
	args := strings.Fields(line[2:])
	if len(args) == 0 || !systemTool(args[0]) {
		return ErrUnsupportedInstall
	}
	if strings.Contains(binary, "/node_modules/") && !systemPath(binary) {
		return ErrUnsupportedInstall
	}
	if filepath.Base(args[0]) != "env" {
		return nil
	}
	if len(args) != 2 || filepath.Base(args[1]) != args[1] {
		return ErrUnsupportedInstall
	}
	for _, kv := range cmd.Env {
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			for _, dir := range filepath.SplitList(path) {
				if systemTool(filepath.Join(dir, args[1])) {
					return nil
				}
			}
		}
	}
	return ErrUnsupportedInstall
}

func systemPath(path string) bool {
	for _, root := range system {
		if holds(root, path) {
			return true
		}
	}
	return false
}

func systemTool(path string) bool {
	if !systemPath(path) || filepath.Clean(path) != path {
		return false
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || !systemPath(real) {
		return false
	}
	_, err = exec.LookPath(real)
	return err == nil
}
