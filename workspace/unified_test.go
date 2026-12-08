package workspace

import (
	"fmt"
	"strings"
	"testing"
)

// Two edits at the two ends of a long file are two changed lines, not a
// rewrite of the whole file.
func TestUnifiedCountEditsAtEnds(t *testing.T) {
	var lines []string
	for i := range 3000 {
		lines = append(lines, fmt.Sprintf("line %d\n", i))
	}
	edited := append([]string(nil), lines...)
	edited[0] = "first (clarified)\n"
	edited[len(edited)-1] = "last (clarified)\n"
	a := strings.Join(lines, "")
	b := strings.Join(edited, "")
	_, added, removed := UnifiedCount("queue.go", []byte(a), []byte(b), "modified")
	if added != 2 || removed != 2 {
		t.Fatalf("got %d added and %d removed, want 2 and 2", added, removed)
	}
}
