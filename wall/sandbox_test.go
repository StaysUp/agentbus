package wall

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The Sandbox wall is built, and its settings are the Copy wall's: one write
// rule for both, so the same spec gives the same bytes at either level and
// the checks on a Copy wall hold for it. A level this build does not know is
// refused.
func TestSandboxWallIsCopysToday(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tmp, cp := filepath.Join(dir, "tmp"), filepath.Join(dir, "copy")
	for _, d := range []string{tmp, cp} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w := Wall{Node: "node", Lib: "index.js"}
	sums := map[string]string{}
	for _, level := range []string{Copy, Sandbox} {
		spec := Spec{Level: level, Dir: cp, Keep: []string{tmp}}
		args, sum, err := w.Command(filepath.Join(dir, "wall-"+level), spec, []string{"/bin/true"})
		if err != nil || len(args) < 2 || args[len(args)-2] != "--" || args[len(args)-1] != "/bin/true" {
			t.Fatalf("%s: %q %v", level, args, err)
		}
		sums[level] = sum
		set, err := spec.Settings()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(set)
		sums[level+" settings"] = string(b)
	}
	if sums[Copy+" settings"] != sums[Sandbox+" settings"] {
		t.Errorf("the Sandbox wall's settings differ from Copy's:\n%s\n%s", sums[Sandbox+" settings"], sums[Copy+" settings"])
	}
	if len(sums[Sandbox]) != 64 {
		t.Errorf("the Sandbox wall's settings sum %q", sums[Sandbox])
	}
	if _, _, err := w.Command(filepath.Join(dir, "wall-other"), Spec{Level: "vm", Dir: cp}, []string{"/bin/true"}); err == nil {
		t.Error("a wall of a level this build does not know was built")
	}
	if !Builds(Sandbox) || !Builds(Copy) || Builds("vm") || Builds("") {
		t.Errorf("Builds: %q", Levels)
	}
}
