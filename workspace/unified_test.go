package workspace

import (
	"fmt"
	"strings"
	"testing"
)

// Two changes with at most six kept lines between them share a hunk, as git
// -U3 joins them; seven apart, each gets its own. The join once measured the
// gap in ops, change included, so six kept lines split the hunk in two.
func TestUnifiedJoinsHunksAsGit(t *testing.T) {
	for _, c := range []struct {
		gap  int
		want string
	}{
		{5, "@@ -1,7 +1,7 @@"},
		{6, "@@ -1,8 +1,8 @@"},
		{7, "@@ -1,4 +1,4 @@\n@@ -6,4 +6,4 @@"},
	} {
		var a, b strings.Builder
		for i := 1; i <= c.gap+2; i++ {
			fmt.Fprintf(&a, "line %d\n", i)
			if i == 1 || i == c.gap+2 {
				fmt.Fprintf(&b, "changed %d\n", i)
			} else {
				fmt.Fprintf(&b, "line %d\n", i)
			}
		}
		var hunks []string
		for _, l := range strings.Split(Unified("f", []byte(a.String()), []byte(b.String()), "modified"), "\n") {
			if strings.HasPrefix(l, "@@") {
				hunks = append(hunks, l)
			}
		}
		if got := strings.Join(hunks, "\n"); got != c.want {
			t.Errorf("gap %d: hunks %q, want %q", c.gap, got, c.want)
		}
	}
}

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
