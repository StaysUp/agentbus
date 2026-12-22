package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/wall"
)

// One srt version everywhere: the one the runner's probe accepts
// (wall.Version), the one the tools bundle holds (wall/tools.lock, checked
// as package wall starts), and the one packaging/srt pins, with every
// package locked. install.sh installs the bundle, never srt by npm.
func TestWallPinAgrees(t *testing.T) {
	t.Parallel()
	sh, err := os.ReadFile(filepath.Join(root(t), "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sh), "\ninstall_tools \"$dir\"\n") || strings.Contains(string(sh), "npm ") {
		t.Fatal("install.sh does not install the tools bundle, or still runs npm")
	}
	var pkg struct {
		Engines      map[string]string `json:"engines"`
		Dependencies map[string]string `json:"dependencies"`
	}
	b, err := os.ReadFile(filepath.Join(root(t), "packaging", "srt", "package.json"))
	if err != nil || json.Unmarshal(b, &pkg) != nil {
		t.Fatalf("packaging/srt/package.json: %v", err)
	}
	if len(pkg.Dependencies) != 1 || pkg.Dependencies[wall.Package] != wall.Version || pkg.Engines["node"] != ">="+wall.Node {
		t.Fatalf("packaging/srt/package.json pins %v, node %q; want only %s %s, node >=%s", pkg.Dependencies, pkg.Engines["node"], wall.Package, wall.Version, wall.Node)
	}
	var lock struct {
		Packages map[string]struct {
			Version   string `json:"version"`
			Integrity string `json:"integrity"`
		} `json:"packages"`
	}
	b, err = os.ReadFile(filepath.Join(root(t), "packaging", "srt", "package-lock.json"))
	if err != nil || json.Unmarshal(b, &lock) != nil {
		t.Fatalf("packaging/srt/package-lock.json: %v", err)
	}
	if got := lock.Packages["node_modules/"+wall.Package].Version; got != wall.Version {
		t.Fatalf("the lockfile holds %s %q, want %s", wall.Package, got, wall.Version)
	}
	for name, p := range lock.Packages {
		if name != "" && !strings.HasPrefix(p.Integrity, "sha512-") {
			t.Fatalf("the lockfile's %s has no sha512 integrity", name)
		}
	}
}

// CI runs the real-wall tests on both systems with srt installed and
// AGENTBUS_WALL_REQUIRED=1, so a missing or broken srt fails them instead
// of skipping (2026-12-16: until then every TestRealSrt* skipped in CI). The
// srt it installs is the one packaging/srt locks, checked against
// wall.Version by tools/ci-srt.sh: the version is never typed in the
// workflow, so it cannot drift from the code.
func TestCIRunsTheRealWall(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join(root(t), ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	ci := string(b)
	if strings.Contains(ci, wall.Version) {
		t.Errorf("ci.yml types srt's version %s; tools/ci-srt.sh reads it from wall.Version", wall.Version)
	}
	if n := strings.Count(ci, `sh tools/ci-srt.sh install "$RUNNER_TEMP/srt" >> "$GITHUB_PATH"`); n != 2 {
		t.Errorf("ci.yml installs srt %d times, want once on each system", n)
	}
	if n := strings.Count(ci, `AGENTBUS_WALL_REQUIRED: "1"`); n != 3 {
		t.Errorf("ci.yml requires the wall in %d steps, want 3: macOS's gate-rest, and wall's and run's tests on Linux", n)
	}
	if !strings.Contains(ci, "needs: [ubuntu-rest, ubuntu-group, ubuntu-wall]") {
		t.Error("CI (ubuntu-latest) does not wait for the Linux wall job, so a wall regression would not fail it")
	}
	sh, err := os.ReadFile(filepath.Join(root(t), "tools", "ci-srt.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sh), wall.Version) {
		t.Errorf("tools/ci-srt.sh types srt's version %s; it reads wall.Version", wall.Version)
	}
}
