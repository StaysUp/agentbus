package wall

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// machineWrites are the paths every walled turn writes on this machine,
// whatever its agent: on macOS the Security framework's MDS lock in the
// user's cache folder, which /usr/bin/security opens for writing to read the
// login Keychain (Claude Code and gh's go-keyring run it). Without it the
// read fails: Claude Code said "Not logged in" and gh got a 401 (measured
// 2026-12-07, srt 0.0.83, macOS 13). That one file, nothing else of
// /private/var/folders. A test sets it.
var machineWrites = keychainLock

var keychainOnce struct {
	sync.Once
	dir string
}

// keychainLock is DARWIN_USER_CACHE_DIR/mds/mds.lock, below that folder, or
// none when the folder cannot be read (the Keychain then fails visibly, as it
// did).
func keychainLock() []Rooted {
	keychainOnce.Do(func() {
		out, err := exec.Command("/usr/bin/getconf", "DARWIN_USER_CACHE_DIR").Output()
		if err != nil {
			return
		}
		dir := strings.TrimSpace(string(out))
		if !filepath.IsAbs(dir) {
			return
		}
		keychainOnce.dir = dir
	})
	if keychainOnce.dir == "" {
		return nil
	}
	return []Rooted{{Root: keychainOnce.dir, Rel: filepath.Join("mds", "mds.lock")}}
}

var devToolsOnce struct {
	sync.Once
	dir string
}

// MachinePath are the folders a walled turn's PATH holds just ahead of
// /usr/bin on this machine (run's wallPath): on macOS the developer tools
// folder's usr/bin, as xcode-select -p names it (Xcode's, or the Command
// Line Tools'), read once. /usr/bin's git, make and python3 are xcrun
// shims, and a shim keeps a cache of tool paths, xcrun_db, in the Darwin
// user temp folder: with HOME changed (a test with HOME in a temp folder,
// agy's session home) every call missed it, tried to write a new one there,
// was refused, printed "couldn't create cache file" and took about 0.8 s
// to start xcodebuild (measured 2026-12-11, macOS 13). That folder is
// shared by every process of the person and xcrun outside the wall trusts
// the cache, so it stays refused; with the real programs ahead of /usr/bin
// no shim runs. None when xcode-select names no folder of programs: the
// shims then run as before.
func MachinePath() []string {
	devToolsOnce.Do(func() {
		out, err := exec.Command("/usr/bin/xcode-select", "-p").Output()
		if err != nil {
			return
		}
		dir := strings.TrimSpace(string(out))
		if !filepath.IsAbs(dir) {
			return
		}
		bin := filepath.Join(dir, "usr", "bin")
		if fi, err := os.Stat(bin); err == nil && fi.IsDir() {
			devToolsOnce.dir = bin
		}
	})
	if devToolsOnce.dir == "" {
		return nil
	}
	return []string{devToolsOnce.dir}
}
