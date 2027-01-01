//go:build integration

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// install.sh puts the release's tools bundle beside the binary's folder, as
// ../libexec/agentbus-tools/<bundle> from it, also when AGENTBUS_INSTALL_DIR
// is relative. Another bundle's folder there is never touched: an agentbus
// still running keeps its own tools. The same bundle again is left as it is;
// one that differs (a repair) replaces it whole.
func TestInstallToolsBesideTheBinary(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join(root(t), "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	fn := func(name string) string {
		i := strings.Index(s, name+"() {")
		j := strings.Index(s[i:], "\n}\n")
		if i < 0 || j < 0 {
			t.Fatalf("install.sh has no %s", name)
		}
		return s[i : i+j+3]
	}
	work, tmp := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "local", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	install := func(file string) {
		t.Helper()
		bundle := filepath.Join(tmp, "libexec", "agentbus-tools")
		if err := os.RemoveAll(bundle); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(bundle, "2", "node", "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bundle, "2", "node", "bin", file), nil, 0o755); err != nil {
			t.Fatal(err)
		}
		script := "set -eu\nversion=0\ntmp=" + tmp + "\n" + fn("say") + fn("install_tools") + `install_tools local/bin`
		cmd := exec.Command("sh", "-c", script)
		cmd.Dir = work
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "Installed AgentBus's tools") {
			t.Fatalf("%v: %s", err, out)
		}
	}
	tools := filepath.Join(work, "local", "libexec", "agentbus-tools")
	// A bundle an older install left, which a running agentbus may use.
	other := filepath.Join(tools, "1", "node", "bin", "node")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("bundle 1"), 0o755); err != nil {
		t.Fatal(err)
	}
	installed := filepath.Join(tools, "2", "node", "bin")
	install("node")
	first, err := os.Stat(filepath.Join(installed, "node"))
	if err != nil {
		t.Fatal(err)
	}
	install("node")
	again, err := os.Stat(filepath.Join(installed, "node"))
	if err != nil || !os.SameFile(first, again) {
		t.Fatalf("the same bundle again was copied over: %v", err)
	}
	install("node2")
	entries, err := os.ReadDir(installed)
	if err != nil || len(entries) != 1 || entries[0].Name() != "node2" {
		t.Fatalf("after a bundle that differs: %v %v", entries, err)
	}
	if b, err := os.ReadFile(other); err != nil || string(b) != "bundle 1" {
		t.Fatalf("the other bundle: %q %v", b, err)
	}
	if left, _ := filepath.Glob(filepath.Join(tools, ".*")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}
