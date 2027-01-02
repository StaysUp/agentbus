//go:build integration

package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// localRelease is a folder install.sh installs from (AGENTBUS_RELEASE_URL): a
// release of this machine's system whose agentbus is a script.
func localRelease(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	name := fmt.Sprintf("agentbus_%s_%s_%s.tar.gz", version, runtime.GOOS, runtime.GOARCH)
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.New()
	z := gzip.NewWriter(f)
	w := tar.NewWriter(z)
	for _, bin := range []string{"agentbus", "upgrade080", "upgrade083"} {
		body := "#!/bin/sh\necho " + bin + " " + version + "\n"
		if err := w.WriteHeader(&tar.Header{Name: bin, Mode: 0o755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []interface{ Close() error }{w, z, f} {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	sum.Write(b)
	if err := os.WriteFile(filepath.Join(dir, "checksums.txt"), fmt.Appendf(nil, "%x  %s\n", sum.Sum(nil), name), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// 0.7.8 was often put in /usr/local/bin, and 0.8.0 goes to ~/.local/bin. When the
// older one comes first on PATH, install.sh says so and what to do, and leaves
// it, and everything else outside the install folder, as it was.
func TestInstallSaysWhenAnotherAgentbusComesFirst(t *testing.T) {
	t.Parallel()
	release := localRelease(t, "0.8.0")
	const warning = "another agentbus comes first on your PATH: "
	for _, c := range []struct {
		name  string
		shell string
		// path is what goes before the system's own PATH, of the folders old and new.
		path  func(old, new string) string
		setUp func(t *testing.T, old, new string) // the agentbus in old
		wants []string
		warns bool
	}{
		{name: "an older one first", shell: "/bin/zsh", path: func(old, new string) string { return old + ":" + new }, setUp: oldBinary, warns: true,
			wants: []string{`echo 'export PATH="NEW:$PATH"' >> ~/.zshrc`, "rm 'QUOTED/agentbus'"}},
		{name: "an older one, and the new one's folder not on PATH", shell: "/bin/zsh", path: func(old, new string) string { return old }, setUp: oldBinary, warns: true,
			wants: []string{`echo 'export PATH="NEW:$PATH"' >> ~/.zshrc`}},
		{name: "in fish, which moves a folder only when told", shell: "/usr/bin/fish", path: func(old, new string) string { return old + ":" + new }, setUp: oldBinary, warns: true,
			wants: []string{"fish_add_path --move NEW"}},
		{name: "Homebrew's", shell: "/bin/zsh", path: func(old, new string) string { return old + ":" + new }, warns: true,
			setUp: func(t *testing.T, old, new string) {
				cellar := filepath.Join(filepath.Dir(old), "Cellar", "agentbus", "0.7.8", "bin")
				oldBinary(t, cellar, new)
				if err := os.Symlink("../Cellar/agentbus/0.7.8/bin/agentbus", filepath.Join(old, "agentbus")); err != nil {
					t.Fatal(err)
				}
			}, wants: []string{"brew uninstall agentbus"}},
		{name: "an older one after the new one", shell: "/bin/zsh", path: func(old, new string) string { return new + ":" + old }, setUp: oldBinary},
		{name: "a link to the new one", shell: "/bin/zsh", path: func(old, new string) string { return old + ":" + new },
			setUp: func(t *testing.T, old, new string) {
				if err := os.Symlink(filepath.Join(new, "agentbus"), filepath.Join(old, "agentbus")); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "none", shell: "/bin/zsh", path: func(old, new string) string { return new }, setUp: func(*testing.T, string, string) {}},
		{name: "none, and the new one's folder not on PATH", shell: "/bin/zsh", path: func(old, new string) string { return old }, setUp: func(*testing.T, string, string) {},
			wants: []string{"Note: NEW is not on your PATH", `echo 'export PATH="NEW:$PATH"' >> ~/.zshrc`}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			old, dir := filepath.Join(home, "old", "it's"), filepath.Join(home, ".local", "bin")
			if err := os.MkdirAll(old, 0o755); err != nil {
				t.Fatal(err)
			}
			c.setUp(t, old, dir)
			before := bytesBelow(t, filepath.Join(home, "old"))
			cmd := exec.Command("sh", filepath.Join(root(t), "install.sh"))
			cmd.Env = append(ownEnv(t).Environ(), "HOME="+home, "SHELL="+c.shell, "PATH="+c.path(old, dir)+":/usr/bin:/bin:/usr/sbin:/sbin",
				"AGENTBUS_INSTALL_DIR=", "AGENTBUS_VERSION=0.8.0", "AGENTBUS_RELEASE_URL=file://"+release)
			b, err := cmd.CombinedOutput()
			out := string(b)
			if err != nil {
				t.Fatalf("install.sh: %v\n%s", err, out)
			}
			if got := strings.Contains(out, warning+filepath.Join(old, "agentbus")+"\n"); got != c.warns || !c.warns && strings.Contains(out, warning) {
				t.Errorf("it warns: %v, want %v:\n%s", got, c.warns, out)
			}
			for _, w := range c.wants {
				if w = strings.NewReplacer("QUOTED", strings.ReplaceAll(old, "'", `'\''`), "NEW", dir).Replace(w); !strings.Contains(out, w) {
					t.Errorf("no %q in:\n%s", w, out)
				}
			}
			if !strings.Contains(out, "Next: '") {
				t.Errorf("no next step in:\n%s", out)
			}
			sameBytes(t, "install.sh", bytesBelow(t, filepath.Join(home, "old")), before)
			made, err := os.ReadDir(home)
			if err != nil || len(made) != 2 {
				t.Errorf("it left %v in the home folder (%v), want .local and old", made, err)
			}
			for _, bin := range []string{"agentbus", "upgrade080", "upgrade083"} {
				if fi, err := os.Stat(filepath.Join(dir, bin)); err != nil || fi.Mode().Perm() != 0o755 {
					t.Errorf("%s is not installed to run: %v", bin, err)
				}
			}
		})
	}
}

// oldBinary puts an agentbus of 0.7.8 in dir.
func oldBinary(t *testing.T, dir, _ string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agentbus"), []byte("#!/bin/sh\necho agentbus 0.7.8\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}
