package wall

import (
	"os"
	"path/filepath"
	"testing"
)

// The Copy wall is the one wall: a level this build does not know, sandbox of
// a release before 0.7.4 among them, is refused, never built as another.
func TestOneWall(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cp := filepath.Join(dir, "copy")
	if err := os.Mkdir(cp, 0o700); err != nil {
		t.Fatal(err)
	}
	files := realTemp(t)
	for _, level := range []string{Copy, "sandbox", "vm", ""} {
		h, err := New(goldenLook(t)).Wrap(Result{Engine: Engine, Version: Version, Levels: []string{level}}, Spec{Files: files, Dir: cp, Network: NetworkOpen}, nil, []string{"/bin/true"})
		if built := err == nil && len(h.Settings()) == 64; built != (level == Copy) || Builds(level) != (level == Copy) {
			t.Errorf("level %q: built %v (%v), Builds %v", level, built, err, Builds(level))
		}
	}
}
