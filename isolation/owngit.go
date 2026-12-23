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

	"golang.org/x/sys/unix"
)

// ownGit is standaloneGit for a fork's top, whose .git came from a copy a
// turn wrote: the top is read only through a root on it, and only a git
// folder all inside it is used, one whose store is its own (no commondir)
// that holds no link and borrows no other store's objects. A .git file or link at the top only goes. So no
// gitdir, commondir or core.excludesFile a turn wrote brings another repo's
// objects or a file outside the copy into the fork.
//
// dir is the copy's own folder, which the runner made; name is a top in it
// ("" for a copy of one folder), opened through a root on dir, so a top a
// turn swapped for a link out of the copy is never opened.
func ownGit(ctx context.Context, dir, name, tmp string) error {
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return err
	}
	rt, err := openTop(dir, name)
	if err != nil {
		return err
	}
	defer rt.Close()
	fi, err := rt.Lstat(".git")
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case !fi.IsDir():
		return rt.Remove(".git")
	}
	old, err := os.MkdirTemp(tmp, "oldgit-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(old)
	if err := renameOut(rt, ".git", filepath.Join(old, "git")); err != nil {
		return err
	}
	from := filepath.Join(old, "git")
	// A store that borrows another's (alternates) is not all inside either.
	if commonDir(from) != from || !noLinks(from) || hasAlternates(filepath.Join(from, "objects")) {
		return nil
	}
	// Its config is a turn's: git reads only the keys a repo needs, from
	// that file alone, never an include it names.
	if err := plainConfig(ctx, from); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	scratch, err := os.MkdirTemp(tmp, "newgit-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	built := filepath.Join(scratch, ".git")
	// The repo's excludes file is read inside the copy only, and only when
	// it is a regular file there (readInRoot): a path out of it, a link or a
	// named pipe a turn put there is never opened.
	excludes := func(p string) ([]byte, error) {
		if filepath.IsAbs(p) {
			return nil, fs.ErrNotExist
		}
		b, ok := readInRoot(rt, p)
		if !ok {
			return nil, fs.ErrNotExist
		}
		return b, nil
	}
	if err := buildStandalone(ctx, from, from, built, true, excludes); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	return renameIn(built, rt, ".git")
}

// plainConfig rewrites the config of the git folder dir, which a turn wrote,
// and its config.worktree when extensions.worktreeConfig is on (git reads it
// only then), to only the keys buildStandalone reads, each read from that
// file alone (--no-includes), so no [include] or [includeIf] path either
// names is read. Each file keeps its keys in their order, so git reads them
// with the same precedence.
func plainConfig(ctx context.Context, dir string) error {
	if err := plainConfigFile(ctx, filepath.Join(dir, "config")); err != nil {
		return err
	}
	b, code, err := gitConfig(ctx, "--file", filepath.Join(dir, "config"), "--type=bool", "--get", "extensions.worktreeconfig")
	if err != nil {
		return err
	}
	if code != 0 || strings.TrimSpace(string(b)) != "true" {
		return nil
	}
	return plainConfigFile(ctx, filepath.Join(dir, "config.worktree"))
}

// plainKeys are the keys plainConfig keeps.
const plainKeys = `^(core\.(repositoryformatversion|autocrlf|eol|safecrlf|filemode|symlinks|ignorecase|precomposeunicode|checkstat|trustctime|excludesfile)|user\.(name|email)|extensions\..*)$`

// bareTrue are the kept keys git reads with git_config_bool, where a key
// with no "=" is true (git 2.37.1: config.c git_default_core_config, and
// setup.c handle_extension_v0 for the extensions; core.autocrlf and
// core.safecrlf take one word more, which a bare key is not).
var bareTrue = map[string]bool{
	"core.filemode": true, "core.symlinks": true, "core.ignorecase": true,
	"core.trustctime": true, "core.precomposeunicode": true,
	"core.autocrlf": true, "core.safecrlf": true,
	"extensions.worktreeconfig": true, "extensions.preciousobjects": true,
}

// plainConfigFile is plainConfig for one file; a file not there stays so.
func plainConfigFile(ctx context.Context, file string) error {
	if _, err := os.Lstat(file); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	b, code, err := gitConfig(ctx, "--file", file, "--no-includes", "-z", "--get-regexp", plainKeys)
	if err != nil {
		return err
	}
	clean := file + ".plain"
	if err := os.WriteFile(clean, nil, 0o600); err != nil {
		return err
	}
	if code == 0 {
		for _, kv := range strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00") {
			k, v, valued := strings.Cut(kv, "\n")
			if !valued && bareTrue[k] {
				v, valued = "true", true // git's true; an empty value is false
			}
			if valued {
				if _, _, err := gitConfig(ctx, "--file", clean, "--add", k, v); err != nil {
					return err
				}
				continue
			}
			// Any other bare key stays bare, as git reads it: git config
			// cannot write one, so it goes in as a section of its own. k is
			// git's own spelling of a key of plainKeys: section.name.
			sec, name, ok := strings.Cut(k, ".")
			if !ok || strings.Contains(name, ".") {
				continue
			}
			if err := appendTo(clean, "["+sec+"]\n\t"+name+"\n"); err != nil {
				return err
			}
		}
	}
	return os.Rename(clean, file)
}

// appendTo adds text at the end of file.
func appendTo(file, text string) error {
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// gitConfig runs git config with args in the sealed environment, and says
// 1 for git's "none".
func gitConfig(ctx context.Context, args ...string) ([]byte, int, error) {
	cmd := privateGit(ctx, append([]string{"config"}, args...)...)
	cmd.Env = sealedGitEnv()
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		return nil, 1, nil
	}
	if err != nil {
		return nil, -1, gitOr(ctx, errStandalone)
	}
	return out.Bytes(), 0, nil
}

// openTop opens the top name of the copy dir as a root, looked up in dir
// only: a link that leads out of dir fails to open.
func openTop(dir, name string) (*os.Root, error) {
	d, err := os.OpenRoot(dir)
	if err != nil || name == "" {
		return d, err
	}
	defer d.Close()
	return d.OpenRoot(name)
}

// renameOut moves the entry name of d, looked up in d only, to the runner's
// own path to.
func renameOut(d *os.Root, name, to string) error {
	df, err := d.Open(".")
	if err != nil {
		return err
	}
	defer df.Close()
	return unix.Renameat(int(df.Fd()), name, unix.AT_FDCWD, to)
}

// renameIn moves the runner's own from to the entry name of d, looked up in
// d only.
func renameIn(from string, d *os.Root, name string) error {
	df, err := d.Open(".")
	if err != nil {
		return err
	}
	defer df.Close()
	return unix.Renameat(unix.AT_FDCWD, from, int(df.Fd()), name)
}
