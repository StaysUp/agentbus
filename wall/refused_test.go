package wall

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Refusals reads the launcher's file: writes only, each (process,
// operation, path) once in the order first seen, at most RefusalsKept, and
// how many distinct ones were past those. A line it cannot read is passed
// over; no file is none.
func TestRefusalsReadsWritesOnceEach(t *testing.T) {
	dir := t.TempDir()
	if l, m := Refusals(dir); l != nil || m != 0 {
		t.Fatalf("no file: %v %d", l, m)
	}
	lines := []string{
		`{"line":"bash(12) deny(1) file-write-create /private/tmp/x"}`,
		`{"line":"bash(12) deny(1) file-write-create /private/tmp/x"}`,
		`{"line":"bash(13) deny(1) file-write-create /private/tmp/x"}`,
		`{"line":"node(7) deny(1) file-read-data /Users/me/.agentbus/token"}`,
		`{"line":"node(7) deny(1) mach-lookup com.apple.x"}`,
		`not json`,
		`{"line":"Google Chrome Helper(99) deny(1) file-write-data /Users/me/a b/c"}`,
		`{"line":"codex(5) deny(1) file-write-unlink /Users/me/.codex/tmp/arg0"}`,
	}
	for i := 0; i < RefusalsKept+3; i++ {
		lines = append(lines, fmt.Sprintf(`{"line":"sh(1) deny(1) file-write-create /private/tmp/f%d"}`, i))
	}
	if err := os.WriteFile(filepath.Join(dir, refusedFile), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	list, more := Refusals(dir)
	want := []Refusal{
		{Path: "/private/tmp/x", Operation: "file-write-create", Process: "bash"},
		{Path: "/Users/me/a b/c", Operation: "file-write-data", Process: "Google Chrome Helper"},
		{Path: "/Users/me/.codex/tmp/arg0", Operation: "file-write-unlink", Process: "codex"},
	}
	if len(list) != RefusalsKept || !slices.Equal(list[:3], want) {
		t.Fatalf("refusals %v, want %d starting %v", list, RefusalsKept, want)
	}
	if more != 6 {
		t.Errorf("more %d, want 6", more)
	}
}
