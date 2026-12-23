//go:build integration

package run

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The xcrun shim reads xcrun_db, which a walled turn's environment points
// at the session's own cache (cacheEnv): with HOME changed it misses any
// cache, and it writes its new one there, not in the system's temp folder,
// which the wall refuses. No wall here, so it runs inside an agent's own
// Copy turn too; TestRealSrtXcrunCacheInTheSessionCache is the walled one.
func TestXcrunKeepsItsCacheInTheSessionCache(t *testing.T) {
	if _, err := os.Stat("/usr/bin/xcrun"); err != nil {
		t.Skip("no xcrun on this machine")
	}
	own := t.TempDir()
	cmd := exec.Command("/usr/bin/git", "--version")
	// xcrun_nocache, set by a caller, would make xcrun skip its cache and
	// the test fail for a reason not its own.
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "xcrun_nocache=") {
			env = append(env, kv)
		}
	}
	cmd.Env = setEnv(env, append([]string{"HOME=" + t.TempDir(), "xcrun_verbose=1"}, cacheVars(own, nil)...))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git --version: %v\n%s", err, out)
	}
	db := filepath.Join(own, "xcrun_db")
	if _, err := os.Stat(db); err != nil {
		t.Errorf("no xcrun cache in the session's cache (%v); xcrun said:\n%s", err, out)
	}
	if !strings.Contains(string(out), "xcrun_db = '"+db+"'") {
		t.Errorf("xcrun did not name %s as its cache:\n%s", db, out)
	}
}
