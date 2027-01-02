package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// install.sh still installs the tools bundle a release up to 0.7.8 carries
// in its tarball, and for no later release, and never installs srt by npm.
func TestInstallKeepsTheOldBundle(t *testing.T) {
	t.Parallel()
	sh, err := os.ReadFile(filepath.Join(root(t), "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sh), "\nif old_release; then\n  install_tools \"$dir\"\nfi\n") || strings.Contains(string(sh), "npm ") {
		t.Fatal("install.sh does not install an old release's tools bundle, or runs npm")
	}
	fn := shFunc(t, string(sh), "old_release")
	for v, old := range map[string]bool{"0.6.11": true, "0.7.8": true, "0.7.8-check.1": true,
		"0.7.9": false, "0.7.80": false, "0.8.0": false, "0.10.1": false, "1.0.0": false} {
		err := exec.Command("sh", "-c", "version="+v+"\n"+fn+"old_release").Run()
		if _, exit := err.(*exec.ExitError); err != nil && !exit {
			t.Fatal(err)
		}
		if (err == nil) != old {
			t.Errorf("%s: old_release %v, want %v", v, err == nil, old)
		}
	}
}
