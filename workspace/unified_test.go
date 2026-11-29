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
