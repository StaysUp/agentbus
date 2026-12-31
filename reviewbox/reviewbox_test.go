package reviewbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestReviewBoxLayout(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		if Wrap(&exec.Cmd{}, Spec{}) == nil {
			t.Fatal("review started without Linux isolation")
		}
		return
	}
	root, source := t.TempDir(), t.TempDir()
	dir := func(name string) string {
		path := filepath.Join(root, name)
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	checkout, scratch, temp := dir("checkout"), dir("scratch"), dir("temp")
	link := filepath.Join(root, "link")
	if err := os.Symlink(source, link); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", "true")
	cmd.Dir, cmd.Env = checkout, []string{"LD_PRELOAD=bad", "HOME=" + temp}
	for _, spec := range []Spec{
		{Source: source, Scratch: checkout},
		{Source: source, Scratch: source},
		{Source: source, Scratch: scratch, Write: []string{root}},
		{Source: source, Scratch: scratch, Write: []string{link}},
		{Source: source, Scratch: scratch, Protected: []string{scratch}},
		{Source: source, Scratch: scratch, Protected: []string{scratch + "/private"}},
		{Source: source, Scratch: scratch, Protected: []string{root}},
		{Source: source, Scratch: scratch, Protected: []string{"/bin/sh"}},
		{Source: source, Scratch: scratch, Read: []string{"/sys"}},
		{Source: source, Scratch: scratch, Write: []string{"/dev"}},
		{Source: source, Scratch: scratch, Read: []string{"/proc"}},
		{Source: source, Scratch: scratch, Read: []string{"relative"}},
		{Source: source, Scratch: scratch, Read: []string{"/usr/bin"}},
		{Source: "/usr/bin", Scratch: scratch},
	} {
		if wrap(cmd, spec, "/bin/bwrap") == nil || cmd.Path != "/bin/sh" {
			t.Fatal("did not reject unsafe mounts before changing the command")
		}
	}
	s := Spec{Source: source, Scratch: scratch, Write: []string{temp}, Protected: []string{root + "/token"}}
	if err := wrap(cmd, s, "/bin/bwrap"); err != nil {
		t.Fatal(err)
	}
	if cmd.Path != "/bin/bwrap" || cmd.Dir != "/" || !slices.Equal(cmd.Env, []string{"HOME=" + temp}) ||
		slices.Contains(cmd.Args, root) || slices.Contains(cmd.Args, source) {
		t.Fatal("exposed the runner to the review")
	}
}

// A runner may find a tool and its interpreter through PATH in the
// person's home. A review has neither that PATH nor the package folder.
func TestReviewBoxInstall(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux runner")
	}
	bin := filepath.Join(t.TempDir(), "bin")
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	pkg := "../lib/node_modules/@openai/codex/bin/codex.js"
	write(filepath.Join(bin, pkg), "#!/usr/bin/env node\n")
	write(filepath.Join(bin, "stand-in-node"), "#!/bin/sh\n")
	write(filepath.Join(bin, "supported"), "#!/usr/bin/env sh\n")
	write(filepath.Join(bin, "launcher"), "#!/usr/bin/env stand-in-node\n")
	write(filepath.Join(bin, "direct"), "#!"+filepath.Join(bin, "stand-in-node")+"\n")
	if err := os.Symlink(pkg, filepath.Join(bin, "codex")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	s := Spec{Scratch: t.TempDir(), Source: t.TempDir()}
	cmd := exec.Command("supported")
	cmd.Dir, cmd.Env = t.TempDir(), []string{"PATH=/usr/bin:/bin"}
	if err := wrap(cmd, s, "/bin/bwrap"); err != nil || slices.Contains(cmd.Args, bin) {
		t.Fatalf("standalone script with a system interpreter: %v", err)
	}
	for _, name := range []string{"codex", "launcher", "direct"} {
		cmd := exec.Command(name)
		cmd.Dir, cmd.Env = t.TempDir(), []string{"PATH=/usr/bin:/bin"}
		if err := wrap(cmd, s, "/bin/bwrap"); err != ErrUnsupportedInstall || cmd.Path != filepath.Join(bin, name) {
			t.Errorf("%s: want an explicit refusal before changing the command, got %v", name, err)
		}
	}
}
