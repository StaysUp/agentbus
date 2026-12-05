package isolation

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The method the report gives a folder is the one a new copy of it gets
// under auto: a folder on the disk of the runner's copies gets a clone
// (APFS) or reflinks where that disk can make them, else a plain copy with
// the reason, in a space's Fallback words. On this Mac's APFS temp folder
// that is a clone with nothing to explain.
func TestPlanIsWhatACopyGets(t *testing.T) {
	src, work := t.TempDir(), filepath.Join(t.TempDir(), "w")
	fixture(t, src, map[string]string{"a.txt": "a"})
	plan := PlanFor(src, work)
	b, _ := For(Auto, src)
	s, err := b.Open(Request{ID: "job_1", Workdir: work, Folder: src})
	if err != nil {
		t.Fatal(err)
	}
	defer Close(s)
	if plan.Method != s.Method {
		t.Fatalf("the plan says %q (%s), and the copy was made by %q (%s)", plan.Method, plan.Fallback, s.Method, s.Fallback)
	}
	// A plain copy always says why. A reflink may carry the overlay's
	// refusal on Linux, which is then the space's own Fallback word for word.
	if plan.Method == MethodCopy && plan.Fallback == "" {
		t.Fatalf("a plain copy without its reason: %+v", plan)
	}
	if plan.Method != MethodCopy && s.Fallback != "" && plan.Fallback != s.Fallback {
		t.Fatalf("the plan's fallback %q, the space's %q", plan.Fallback, s.Fallback)
	}
	if runtime.GOOS == "darwin" && (plan.Method != MethodClone || plan.Fallback != "") {
		t.Fatalf("a folder on the APFS disk of the copies: %+v, want a clone", plan)
	}
}

// A folder on another disk than the runner's copies cannot be cloned or
// reflinked into them: a plain copy, and the reason says so. /dev is a
// folder on a disk of its own on macOS and Linux.
func TestPlanOfAFolderOnAnotherDisk(t *testing.T) {
	work := filepath.Join(t.TempDir(), "w")
	plan := planWith(false, "", "/dev", work)
	if plan.Method != MethodCopy || !strings.HasSuffix(plan.Fallback, "; copy was used") {
		t.Fatalf("a folder on another disk: %+v", plan)
	}
	if !strings.Contains(plan.Fallback, "the folder is on another disk than this runner's copies") &&
		!strings.Contains(plan.Fallback, "cannot clone") && !strings.Contains(plan.Fallback, "cannot reflink") {
		t.Fatalf("the reason: %q", plan.Fallback)
	}
	if runtime.GOOS == "darwin" && plan.Fallback != "clone cannot be used here: the folder is on another disk than this runner's copies; copy was used" {
		t.Fatalf("on macOS: %q", plan.Fallback)
	}
}

// Where auto tries an overlay first and the machine cannot mount one, the
// reason leads the fallback in the words a space's Fallback uses for it
// (fallback.Open); where it can, every folder gets an overlay.
func TestPlanWhenOverlayIsUnavailable(t *testing.T) {
	src, work := t.TempDir(), filepath.Join(t.TempDir(), "w")
	const why = "this kernel has no overlay filesystem"
	plan := planWith(true, why, src, work)
	if !strings.HasPrefix(plan.Fallback, (&Unavailable{Overlay, why}).Error()+"; ") || plan.Method == MethodOverlay {
		t.Fatalf("no overlay: %+v", plan)
	}
	if !strings.HasSuffix(plan.Fallback, "; copy was used") {
		t.Fatalf("the fallback does not end with the backend used: %+v", plan)
	}
	// The overlay's refusal alone, where the disk can make a fast copy, is
	// the Fallback a space records (fallback.Open).
	if plan.Method != MethodCopy && plan.Fallback != (&Unavailable{Overlay, why}).Error()+"; copy was used" {
		t.Fatalf("not a space's words: %q", plan.Fallback)
	}
	if got := planWith(true, "", "/dev", work); got.Method != MethodOverlay || got.Fallback != "" {
		t.Fatalf("an overlay that mounts: %+v", got)
	}
	// This machine's own answer: on any OS but Linux, why is always said.
	if runtime.GOOS != "linux" && OverlayHere(work) == "" {
		t.Fatal("no reason given for no overlay here")
	}
}
