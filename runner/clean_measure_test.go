package runner

// Two tests of rounds 10 and 11 of the disk work that are not about homes,
// kept when home removal left the change (Agy's review, 12-22, P2).

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/queue"
)

// The retired clean keeps a copy's record of use when the copy could not be
// removed (its record unreadable), and when a job holds the copy.
func TestRetiredCleanKeepsTheStampOfACopyItKept(t *testing.T) {
	r, root := storageRunner(t)
	storageControl(t, r)
	copies := filepath.Join(root, "work", "copies")
	const sess = "s_0123456789abcdef"
	writeN(t, filepath.Join(copies, ".isolation", sess, "space.json"), 10) // not JSON
	r.markUsed(keyOf(t, sess), time.Now())
	r.clean(context.Background(), queue.Workspace{Session: sess, Kind: queue.WorkspaceCopy, Space: sess})
	if _, err := os.Lstat(r.usedPath(keyOf(t, sess))); err != nil {
		t.Errorf("the record of use of a copy the clean could not remove: %v, want it kept", err)
	}

	const held = "s_fedcba9876543210"
	r.markUsed(keyOf(t, held), time.Now())
	release, _ := r.tryHoldCopy(keyOf(t, held))
	defer release()
	r.clean(context.Background(), queue.Workspace{Session: held, Kind: queue.WorkspaceCopy, Space: held})
	if _, err := os.Lstat(r.usedPath(keyOf(t, held))); err != nil {
		t.Errorf("the record of use of a copy a job holds: %v, want it kept", err)
	}
}

// A part outside the runner's folder (a temp root) is measured on its own
// filesystem, never on the workdir's: one on another filesystem would count
// as nothing. A part inside is measured on the workdir's.
func TestOutsidePartsMeasureOnTheirOwnFilesystem(t *testing.T) {
	work, outside := t.TempDir(), t.TempDir()
	const other = 1<<63 + 7 // a filesystem neither is on
	fi, err := os.Lstat(outside)
	if err != nil {
		t.Fatal(err)
	}
	if got := devFor(outside, work, other); got != devOf(fi) {
		t.Errorf("an outside part is measured on %d, want its own %d", got, devOf(fi))
	}
	if got := devFor(filepath.Join(work, "copies", "x"), work, other); got != other {
		t.Errorf("a part in the runner's folder is measured on %d, want the workdir's", got)
	}
}
