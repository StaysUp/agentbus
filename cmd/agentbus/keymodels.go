package main

// A list of the models a harness takes on an API key from the harness's own
// listing (harness.KeyModelLister: agy models), run unmodified on control in
// a clean home of its own with a placeholder key and no call. No login is
// involved. Control runs no CLI for a plan's models since 0.6.11: those come
// from the runners' reports, or the registry entry's fixed list.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/models"
)

// modelHomesDir holds the homes of key listings of models running now, in the
// data folder.
const modelHomesDir = "model-homes"

// modelServerWait bounds one listing.
const modelServerWait = time.Minute

// homeEnv are the variables that point a program at a folder of this
// user's home: a listing goes without them (as run's homeVars).
var homeEnv = []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"}

// keyListingPlaceholder is the API key a key listing runs with: not a key.
// The listing needs one set (harness.KeyModelLister) and makes no call.
const keyListingPlaceholder = "agentbus-listing-no-key"

// keyListingOut bounds what a key listing prints.
const keyListingOut = 1 << 20

// keyListingDrain is how long a key listing's output is still read once its
// program has ended or its time is up. What the program printed is in the
// pipe by then; a process it started that keeps the output open is not
// waited for past it.
const keyListingDrain = time.Second

// keyModelLister runs a harness's own listing of the models it takes on an
// API key (harness.KeyModelLister: agy models): unmodified, in a clean home
// of its own, made for the one listing
// and removed after, with none of this user's home variables, bounded, in
// its own process group. Its key is a placeholder, never the person's, and
// only its standard output is read, for models.Lines. Errors are fixed
// wording.
func keyModelLister(c config) func(ctx context.Context, name string) ([]byte, error) {
	return func(ctx context.Context, name string) ([]byte, error) {
		h, ok := harness.Get(name)
		if !ok {
			return nil, models.ErrServer
		}
		kl, ok := h.(harness.KeyModelLister)
		if !ok {
			return nil, models.ErrServer
		}
		info := h.Info()
		bin, err := c.lookPath(name)
		if err != nil {
			return nil, errors.New(info.Label + " is not installed where control runs, so its models cannot be listed; install " + info.InstallHint())
		}
		dir := filepath.Join(c.home, modelHomesDir)
		if os.MkdirAll(dir, 0o700) != nil {
			return nil, models.ErrServer
		}
		home, err := os.MkdirTemp(dir, name+"-key-")
		if err != nil {
			return nil, models.ErrServer
		}
		defer os.RemoveAll(home)
		env, args := kl.WireKeyModels(keyListingPlaceholder)
		parent := slices.DeleteFunc(c.environ(), func(kv string) bool {
			k, _, _ := strings.Cut(kv, "=")
			return slices.Contains(homeEnv, k)
		})
		ctx, cancel := context.WithTimeout(ctx, modelServerWait)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Env = childEnv(parent, append([]string{"HOME=" + home}, env...))
		cmd.Dir = home
		// Its own process group, so a timeout stops whatever it started.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		// What it started can keep its output open after it has ended, and
		// can leave its group, where the kill above does not reach it: the
		// listing does not wait for that (as run.RunCommand's WaitDelay).
		cmd.WaitDelay = keyListingDrain
		var out bytes.Buffer
		cmd.Stdout = &cappedWriter{b: &out, n: keyListingOut}
		// exec.ErrWaitDelay: it exited with success, and its output was
		// still held open after the drain. What it printed is all read.
		if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
			return nil, errors.New("the harness could not list its models just now")
		}
		return out.Bytes(), nil
	}
}

// cappedWriter keeps the first n bytes written to it and drops the rest.
type cappedWriter struct {
	b *bytes.Buffer
	n int
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	if room := w.n - w.b.Len(); room > 0 {
		w.b.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}
