// Package walltest runs a real-srt test as a program beside a tools bundle,
// so the wall finds the bundle as a real runner does: from the program's own
// path, ../libexec/agentbus-tools/<bundle> (wall/tools.go), with no hook in
// between.
// A test binary of go test lies in a temp folder with nothing beside it, so
// without this a real-srt test outside package wall never saw a bundle
// (found 2026-11-30: run's TestCopyWallRealSrt said srt was not installed).
//
// It imports nothing of the module but racetest, which imports nothing.
package walltest

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/staysup/agentbus/racetest"
)

// BundleEnv names the folder of tools bundles tools/pack-tools.sh built for
// this platform, build/tools/<os>_<arch>/agentbus-tools, which holds the
// bundle in a folder named by its number. Unset, a test runs as before, with
// srt and node from PATH.
const BundleEnv = "ABTEST_TOOLS_BUNDLE"

// childEnv is set in the program Beside starts: the path beside it of the
// folder of bundles.
const childEnv = "ABTEST_WALLTEST_BUNDLE_BESIDE"

// Beside says whether to run the test's body in this process. With
// BundleEnv unset, or in the program Beside started, it is true. Otherwise
// it copies this test binary to <temp>/bin and the folder of bundles to
// <temp>/libexec/agentbus-tools, runs only this test there with no folder
// on PATH that holds srt or node, reports what it said (a skip as a skip),
// and is false.
func Beside(t *testing.T) bool {
	t.Helper()
	bundle := os.Getenv(BundleEnv)
	if bundle == "" || os.Getenv(childEnv) != "" {
		return true
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin", filepath.Base(exe))
	beside := filepath.Join(dir, "libexec", "agentbus-tools")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(beside), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(exe, bin); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cp", "-R", bundle, beside).CombinedOutput(); err != nil {
		t.Fatalf("copying the bundle: %v: %s", err, out)
	}
	cmd := exec.Command(bin, "-test.run=^"+regexp.QuoteMeta(t.Name())+"$", "-test.v", "-test.count=1")
	cmd.Dir, _ = os.Getwd()
	// The child skips the race exit pause (racetest).
	cmd.Env = racetest.Env(append(withoutTools(os.Environ()), childEnv+"="+beside))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("beside the bundle: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "--- SKIP: "+t.Name()) {
		t.Skipf("beside the bundle:\n%s", out)
	}
	if !strings.Contains(string(out), "--- PASS: "+t.Name()) {
		t.Fatalf("beside the bundle, the test did not run:\n%s", out)
	}
	t.Logf("beside the bundle:\n%s", out)
	return false
}

// Root is the folder of bundles beside this program when Beside started it,
// else "". A test checks that its wall's bundle is in there.
func Root() string { return os.Getenv(childEnv) }

// From says a wall's bundle root is as this test runs: "" with no bundle
// beside it, else a bundle in Root.
func From(root string) bool {
	if Root() == "" {
		return root == ""
	}
	return root != "" && filepath.Dir(root) == Root()
}

// withoutTools is env with each PATH folder that holds srt or node left out.
func withoutTools(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if p, ok := strings.CutPrefix(kv, "PATH="); ok {
			var keep []string
			for _, d := range filepath.SplitList(p) {
				if !holds(d, "srt") && !holds(d, "node") {
					keep = append(keep, d)
				}
			}
			kv = "PATH=" + strings.Join(keep, string(filepath.ListSeparator))
		}
		out = append(out, kv)
	}
	return out
}

func holds(dir, name string) bool {
	fi, err := os.Stat(filepath.Join(dir, name))
	return err == nil && !fi.IsDir()
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
