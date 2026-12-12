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
// operation, path) once in the order first seen, every one of them. A line
// it cannot read is passed over; no file is none.
func TestRefusalsReadsWritesOnceEach(t *testing.T) {
	dir := t.TempDir()
	if l := Refusals(dir); l != nil {
		t.Fatalf("no file: %v", l)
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
	for _, name := range []string{"alpha", "beta", "gamma"} {
		lines = append(lines, fmt.Sprintf(`{"line":"sh(1) deny(1) file-write-create /private/tmp/%s"}`, name))
	}
	writeRefused(t, dir, lines)
	want := []Refusal{
		{Path: "/private/tmp/x", Operation: "file-write-create", Process: "bash", Count: 1},
		{Path: "/Users/me/a b/c", Operation: "file-write-data", Process: "Google Chrome Helper", Count: 1},
		{Path: "/Users/me/.codex/tmp/arg0", Operation: "file-write-unlink", Process: "codex", Count: 1},
		{Path: "/private/tmp/alpha", Operation: "file-write-create", Process: "sh", Count: 1},
		{Path: "/private/tmp/beta", Operation: "file-write-create", Process: "sh", Count: 1},
		{Path: "/private/tmp/gamma", Operation: "file-write-create", Process: "sh", Count: 1},
	}
	if got := Refusals(dir); !slices.Equal(got, want) {
		t.Fatalf("refusals %v, want %v", got, want)
	}
}

// A name with a random part (xcrun's cache, mktemp's XXXXXX, a pid or a
// time) is one refusal with a count, not one per name: 500 xcrun_db-*
// writes are one (found 2026-12-11: agy turn t_28485d9c7f73692e had 19
// refusals and 980 more, nearly all xcrun_db-*). A path refused twice
// counts once. Another process, or another folder, is its own.
func TestRefusalsCountARandomNameOnce(t *testing.T) {
	dir := t.TempDir()
	const temp = "/private/var/folders/x8/abc123_def/T/"
	var lines []string
	for i := 0; i < 500; i++ {
		lines = append(lines, fmt.Sprintf(`{"line":"git(%d) deny(1) file-write-create %sxcrun_db-%06X%c"}`, 100+i, temp, i*7919, 'a'+rune(i%26)))
	}
	lines = append(lines,
		`{"line":"git(9) deny(1) file-write-create `+temp+`xcrun_db-000000a"}`,
		`{"line":"git(9) deny(1) file-write-create `+temp+`xcrun_db-000000a"}`,
		`{"line":"make(9) deny(1) file-write-create `+temp+`xcrun_db-Qz81Lm"}`,
		`{"line":"2.1.341(4) deny(1) file-write-create /Users/me/.claude.json.tmp.4182.1765432109876"}`,
		`{"line":"2.1.341(4) deny(1) file-write-create /Users/me/.claude.json.tmp.4183.1765432109999"}`,
		`{"line":"2.1.341(4) deny(1) file-write-create /Users/me/.claude.json.lock"}`,
		`{"line":"bsdtar(3) deny(1) file-write-create /Users/me/t/s1tar.md.8wO9VG"}`,
		`{"line":"bsdtar(3) deny(1) file-write-create /Users/me/u/s1tar.md.7kP2QX"}`,
	)
	writeRefused(t, dir, lines)
	got := Refusals(dir)
	want := []Refusal{
		{Path: temp + "xcrun_db-000000a", Operation: "file-write-create", Process: "git", Count: 500},
		{Path: temp + "xcrun_db-Qz81Lm", Operation: "file-write-create", Process: "make", Count: 1},
		{Path: "/Users/me/.claude.json.tmp.4182.1765432109876", Operation: "file-write-create", Process: "2.1.341", Count: 2},
		{Path: "/Users/me/.claude.json.lock", Operation: "file-write-create", Process: "2.1.341", Count: 1},
		{Path: "/Users/me/t/s1tar.md.8wO9VG", Operation: "file-write-create", Process: "bsdtar", Count: 1},
		{Path: "/Users/me/u/s1tar.md.7kP2QX", Operation: "file-write-create", Process: "bsdtar", Count: 1},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("refusals:\n%v\nwant\n%v", got, want)
	}
}

// fixedPart puts a random piece of the last name as "*" and keeps words.
func TestFixedPart(t *testing.T) {
	for in, want := range map[string]string{
		"/T/xcrun_db-SxFAMMG3":              "/T/xcrun_db-*",
		"/a/.claude.json.tmp.4182.17654321": "/a/.claude.json.tmp.*.*",
		"/a/settings.json":                  "/a/settings.json",
		"/a/cc-socks-501":                   "/a/cc-socks-*",
		"/a/x86_64":                         "/a/x86_64",
		"/ab12cd34ef/config":                "/ab12cd34ef/config",
	} {
		if got := fixedPart(in); got != want {
			t.Errorf("fixedPart(%q) = %q, want %q", in, got, want)
		}
	}
}

func writeRefused(t *testing.T, dir string, lines []string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, refusedFile), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}
