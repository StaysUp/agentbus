package run

import (
	"slices"
	"testing"
)

// Every temp variable ends in a slash, as macOS's own TMPDIR does (macOS
// tar joins $TMPDIR and tar.md.XXXXXX with none), and zsh's TMPPREFIX is in
// the turn's temp folder (zsh writes a here-document there, never in
// TMPDIR). A dir given with a slash gets one, not two.
func TestTempVarsEndInASlash(t *testing.T) {
	for _, dir := range []string{"/w/temps/s1", "/w/temps/s1/"} {
		got := tempVars(dir)
		for _, name := range tempEnv {
			if !slices.Contains(got, name+"=/w/temps/s1/") {
				t.Errorf("tempVars(%q) has no %s=/w/temps/s1/: %q", dir, name, got)
			}
		}
		if !slices.Contains(got, "TMPPREFIX=/w/temps/s1/zsh") {
			t.Errorf("tempVars(%q) has no TMPPREFIX in the folder: %q", dir, got)
		}
	}
}
