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
