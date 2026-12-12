package runner

import (
	"testing"

	"github.com/staysup/agentbus/jobs"
)

// A part always fits a batch on its own, with room for a call's names: so
// every piece goes, whatever its size, one part at a time if need be.
func TestAPartFitsABatch(t *testing.T) {
	if n := wireLen(jobs.PartSize) + 64*2; n > MaxRecordBatch/2 {
		t.Fatalf("a part takes %d of a batch's %d bytes", n, MaxRecordBatch)
	}
	if jobs.PartSize*jobs.MaxParts < 64<<20 {
		t.Fatal("the largest piece a gateway keeps has more parts than control takes")
	}
}
