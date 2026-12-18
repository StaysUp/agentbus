package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// The runner's own folder (DESIGN_packages 16.12). Everything a runner keeps
// on its machine is in it, up's built-in runner's too, and nothing of it is
// in control's data folder or beside it:
//
//	<runner folder>/
//	  state/   the runner's own: its store, identity, folders.json, outbox,
//	           finishes, home records, wall files, blob cache and logs.
//	           Hidden whole from every walled turn (wall.Spec.Data).
//	  work/    what turns use: copies/ (isolation's folder) and homes/
//	           (agents/ and sessions/). A walled turn sees only its own part
//	           (wall.Spec.Own).
//
// AGENTBUS_HOME names control's data folder only, and a runner never reads it.
const runnerHomeEnv = "AGENTBUS_RUNNER_HOME"

// The two halves of the runner's folder, and what is in work/.
const (
	runnerStateDir   = "state"
	runnerWorkDir    = "work"
	workCopiesDir    = "copies"
	workHomesDir     = "homes"
	agentHomesDir    = "agents"
	sessionHomesDir  = "sessions"
	runnerFolderName = "agentbus-runner"
)

// runnerFolder is the runner's own folder: $AGENTBUS_RUNNER_HOME, else
// $XDG_DATA_HOME/agentbus-runner, else ~/.local/share/agentbus-runner. The
// same rule for up's built-in runner, agentbus runner and agentbus join, on
// every machine. A relative AGENTBUS_RUNNER_HOME is refused, as a relative
// AGENTBUS_HOME is (dataFolder).
func runnerFolder(getenv func(string) string) (string, error) {
	if h := getenv(runnerHomeEnv); h != "" {
		if !filepath.IsAbs(h) {
			return "", fmt.Errorf("%s must be an absolute path, and %q is not (a shell expands ~ only outside quotes): set it to the absolute path of the runner's folder, such as \"$HOME/agentbus-runner\"", runnerHomeEnv, h)
		}
		return filepath.Clean(h), nil
	}
	if x := getenv("XDG_DATA_HOME"); x != "" {
		return filepath.Join(x, runnerFolderName), nil
	}
	h := getenv("HOME")
	if h == "" {
		var err error
		if h, err = os.UserHomeDir(); err != nil {
			return "", errors.New("no runner folder: set " + runnerHomeEnv)
		}
	}
	return filepath.Join(h, ".local", "share", runnerFolderName), nil
}

// realRunnerFolder makes the runner's folder, private, and answers its real
// path: links in it are resolved once, at start, and the real path is used
// from then on.
func realRunnerFolder(root string) (string, error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", fmt.Errorf("the runner's folder %s could not be made", root)
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("the runner's folder %s could not be found", root)
	}
	if err := os.Chmod(real, 0o700); err != nil {
		return "", fmt.Errorf("the runner's folder %s could not be made private", real)
	}
	return real, nil
}

// stateOf and workOf are the two halves of the runner's folder root.
func stateOf(root string) string { return filepath.Join(root, runnerStateDir) }
func workOf(root string) string  { return filepath.Join(root, runnerWorkDir) }

// copiesIn is where the runner with work folder work makes its copies.
func copiesIn(work string) string { return filepath.Join(work, workCopiesDir) }

// sessionHomesIn and agentHomesIn are where the runner with work folder work
// keeps session homes and agent homes, a folder each, so what cleans session
// homes never walks an agent home.
func sessionHomesIn(work string) string {
	return filepath.Join(work, workHomesDir, sessionHomesDir)
}
func agentHomesIn(work string) string { return filepath.Join(work, workHomesDir, agentHomesDir) }

// makeWork makes work/ and its folders before any turn runs, and answers
// where session homes are.
func makeWork(work string) (string, error) {
	for _, dir := range []string{work, copiesIn(work), filepath.Join(work, workHomesDir), sessionHomesIn(work), agentHomesIn(work)} {
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("%s could not be made", dir)
		}
		if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
			return "", fmt.Errorf("%s is not a folder", dir)
		}
	}
	return sessionHomesIn(work), nil
}
