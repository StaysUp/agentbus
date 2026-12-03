package workspace

import (
	"strings"
	"testing"
)

// Removing the first line shifts every match. The last line also gains a
// newline, which belongs in its own hunk even when the table is too large.
func TestUnifiedDistantEditsShiftLineNumbers(t *testing.T) {
	middle := strings.Repeat("keep\n", 1500)
	before := []byte("drop\n" + middle + "old")
	after := []byte(middle + "new\n")
	diff, added, removed := UnifiedCount("f", before, after, "modified")
	want := "--- a/f\n+++ b/f\n" +
		"@@ -1,4 +1,3 @@\n-drop\n keep\n keep\n keep\n" +
		"@@ -1499,4 +1498,4 @@\n keep\n keep\n keep\n-old\n\\ No newline at end of file\n+new\n"
	if diff != want || added != 1 || removed != 2 {
		t.Fatalf("got +%d -%d, diff starts with:\n%.240s\nwant +1 -2:\n%s", added, removed, diff, want)
	}
}
