package wall

import (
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
