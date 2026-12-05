package isolation

// What a new copy of a folder gets on this machine, as auto picks it: the
// runner works it out from its own disk and OS and reports it (DESIGN_0_6_11
// 3.0, 3.1b), so control never decides a machine's copy method.

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
)

// Plan is the method a new copy of a folder gets here, and why it is not a
// faster one. Fallback is in a space's Fallback words: each method that
// cannot be used, as Unavailable says it, then "copy was used", the backend
// that makes the copy (fallback.Open). So on Linux, where overlay is
// refused and the disk reflinks, it is the very Fallback the space records,
// and Method still says reflink.
type Plan struct {
	Method   string
	Fallback string
}

// OverlayHere says why this runner cannot mount an overlay in workdir, or ""
// when it can; on any OS but Linux, that overlay is Linux's. It is the
// machine's line of the report.
func OverlayHere(workdir string) string { return overlayWhy(workdir) }

// PlanFor is the method a new copy of folder gets under auto, with workdir
// the folder this runner keeps its copies in: an overlay where Linux lets
// this runner mount one (OverlayHere), else a copy, which is a clone (APFS)
// or reflinks (btrfs, xfs) when workdir's disk can make them and folder is
// on that disk, and a plain copy otherwise. It reads the folder's disk and
// writes only in workdir.
func PlanFor(folder, workdir string) Plan {
	if runtime.GOOS != "linux" {
		return planWith(false, "", folder, workdir)
	}
	return planWith(true, OverlayHere(workdir), folder, workdir)
}

// planWith is PlanFor on a machine where auto tries an overlay first (tries)
// and overlayWhy says why it cannot mount one ("" when it can).
func planWith(tries bool, overlayWhy, folder, workdir string) Plan {
	var steps []string
	if tries {
		if overlayWhy == "" {
			return Plan{Method: MethodOverlay}
		}
		steps = append(steps, (&Unavailable{Overlay, overlayWhy}).Error())
	}
	cow := cowMethod()
	why := cowWhy(workdir)
	if why == "" {
		why = sameDiskWhy(folder, workdir)
	}
	method := cow
	if why != "" {
		steps = append(steps, (&Unavailable{cow, why}).Error())
		method = MethodCopy
	}
	if len(steps) == 0 {
		return Plan{Method: method}
	}
	out := ""
	for _, s := range steps {
		out += s + "; "
	}
	return Plan{Method: method, Fallback: out + Copy + " was used"}
}

// cowMethod is the copy-on-write method this OS's copy tries.
func cowMethod() string {
	if runtime.GOOS == "linux" {
		return MethodReflink
	}
	return MethodClone
}

// sameDiskWhy says why folder cannot be cloned into workdir by its disk, or
// "": a clone or a reflink stays on one disk.
func sameDiskWhy(folder, workdir string) string {
	var f, w syscall.Stat_t
	if syscall.Stat(folder, &f) != nil {
		return "the folder cannot be read on this machine"
	}
	if syscall.Stat(workdir, &w) != nil {
		return "the folder for copies cannot be read"
	}
	if f.Dev != w.Dev {
		return "the folder is on another disk than this runner's copies"
	}
	return ""
}

// cows holds cowWhy's answer per workdir: a disk does not change what it can
// do while the runner runs.
var cows sync.Map

// cowWhy says why workdir's disk cannot make copy-on-write copies, or "". It
// copies a small file in workdir once to find out.
func cowWhy(workdir string) string {
	if v, ok := cows.Load(workdir); ok {
		return v.(string)
	}
	why := cowProbe(workdir)
	cows.Store(workdir, why)
	return why
}

func cowProbe(workdir string) string {
	if err := os.MkdirAll(workdir, 0o700); err != nil {
		return "the folder for copies cannot be written"
	}
	dir, err := os.MkdirTemp(workdir, ".cow-probe-")
	if err != nil {
		return "the folder for copies cannot be written"
	}
	defer os.RemoveAll(dir)
	src := filepath.Join(dir, "a")
	if os.WriteFile(src, []byte("a"), 0o600) != nil {
		return "the folder for copies cannot be written"
	}
	return cowFile(src, filepath.Join(dir, "b"))
}
