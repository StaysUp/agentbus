//go:build integration

package workspace

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// These tests run git, as UnifiedCount does: the diff and its counts are
// git's own (gitdiff.go). They hold that contract, and how the diff is
// made: no setting of the person's or a repository's reaches it, the
// header names the file, and no git is a plain refusal, never a count.

// 519 lines inserted in 40 places of a lockfile are 519 added lines, as git
// counts them, not a rewrite of the middle (#457: +6202/-5683 was shown).
func TestUnifiedCountLockfileFortyPlaces(t *testing.T) {
	a, b := lockfileForty()
	_, added, removed, err := UnifiedCount(context.Background(), "yarn.lock", []byte(strings.Join(a, "")), []byte(strings.Join(b, "")), "modified")
	if err != nil || added != 519 || removed != 0 {
		t.Fatalf("got +%d -%d (%v), want +519 -0", added, removed, err)
	}
}

// Two edits at the two ends of a long file are two changed lines, not a
// rewrite of the whole file (#180).
func TestUnifiedCountEditsAtEnds(t *testing.T) {
	var lines []string
	for i := range 3000 {
		lines = append(lines, fmt.Sprintf("line %d\n", i))
	}
	edited := append([]string(nil), lines...)
	edited[0] = "first (clarified)\n"
	edited[len(edited)-1] = "last (clarified)\n"
	_, added, removed, err := UnifiedCount(context.Background(), "queue.go", []byte(strings.Join(lines, "")), []byte(strings.Join(edited, "")), "modified")
	if err != nil || added != 2 || removed != 2 {
		t.Fatalf("got +%d -%d (%v), want +2 -2", added, removed, err)
	}
}

// The diff is git's patch under the file's own header, one hunk per
// change as git groups them, with git's no-newline marks.
func TestUnifiedIsGitsPatch(t *testing.T) {
	for _, c := range []struct {
		name, a, b, change, want string
	}{
		{"one line in the middle", "1\n2\n3\n4\n5\n6\n7\n8\n9\n", "1\n2\n3\n4\nfive\n6\n7\n8\n9\n", "modified",
			"--- a/dir/f name\n+++ b/dir/f name\n@@ -2,7 +2,7 @@\n 2\n 3\n 4\n-5\n+five\n 6\n 7\n 8\n"},
		{"added", "", "x\ny\n", "added", "--- /dev/null\n+++ b/dir/f name\n@@ -0,0 +1,2 @@\n+x\n+y\n"},
		{"deleted", "x\n", "", "deleted", "--- a/dir/f name\n+++ /dev/null\n@@ -1 +0,0 @@\n-x\n"},
		{"no newline at the end", "a\nb", "a\nc", "modified",
			"--- a/dir/f name\n+++ b/dir/f name\n@@ -1,2 +1,2 @@\n a\n-b\n\\ No newline at end of file\n+c\n\\ No newline at end of file\n"},
		{"two hunks", "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n", "one\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\ntwelve\n", "modified",
			"--- a/dir/f name\n+++ b/dir/f name\n@@ -1,4 +1,4 @@\n-1\n+one\n 2\n 3\n 4\n@@ -9,4 +9,4 @@\n 9\n 10\n 11\n-12\n+twelve\n"},
	} {
		got, _, _, err := UnifiedCount(context.Background(), "dir/f name", []byte(c.a), []byte(c.b), c.change)
		if err != nil || got != c.want {
			t.Errorf("%s (%v):\n%s\nwant:\n%s", c.name, err, got, c.want)
		}
	}
	if d, a, r, err := UnifiedCount(context.Background(), "f", []byte("same\n"), []byte("same\n"), "modified"); err != nil || d != "" || a != 0 || r != 0 {
		t.Fatalf("the same bytes: %q +%d -%d %v", d, a, r, err)
	}
}

// No git setting of the person's reaches the diff: not a global
// diff.algorithm or an external diff (HOME, XDG_CONFIG_HOME), not
// GIT_CONFIG_PARAMETERS or GIT_EXTERNAL_DIFF, not a repository the scratch
// folder sits in.
func TestUnifiedIgnoresThePersonsGitSettings(t *testing.T) {
	home := t.TempDir()
	marker := filepath.Join(home, "ran")
	script := filepath.Join(home, "ext.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := "[diff]\n\talgorithm = histogram\n\texternal = " + script + "\n\tnoprefix = true\n[color]\n\tui = always\n[core]\n\tattributesFile = " + filepath.Join(home, "attrs") + "\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_EXTERNAL_DIFF", script)
	t.Setenv("GIT_CONFIG_PARAMETERS", "'diff.noprefix'='true'")
	a, b := strings.Repeat("x\n", 5)+"y\n", strings.Repeat("x\n", 5)+"z\n"
	d, added, removed, err := UnifiedCount(context.Background(), "f", []byte(a), []byte(b), "modified")
	if err != nil || added != 1 || removed != 1 || !strings.HasPrefix(d, "--- a/f\n+++ b/f\n@@ ") || strings.Contains(d, "\x1b[") {
		t.Fatalf("diff with the person's settings: %q +%d -%d %v", d, added, removed, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the person's external diff ran")
	}
}

// A git that fails, or prints nothing for two sides that differ, gives an
// error, never an empty diff with no counts that reads as no change.
func TestUnifiedGitThatFails(t *testing.T) {
	old := diffProgram.Load()
	t.Cleanup(func() { diffProgram.Store(old) })
	for _, code := range []string{"0", "1", "2"} {
		shim := filepath.Join(t.TempDir(), "git")
		if err := os.WriteFile(shim, []byte("#!/bin/sh\nexit "+code+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		UseDiffGit(shim, nil)
		if d, a, r, err := UnifiedCount(context.Background(), "f", []byte("a\n"), []byte("b\n"), "modified"); err == nil || d != "" || a != 0 || r != 0 {
			t.Fatalf("a git that exits %s with nothing: %q +%d -%d %v, want an error", code, d, a, r, err)
		}
	}
}

// With no git to run, no diff and no count: ErrNoGit, never a guess.
func TestUnifiedWithoutGit(t *testing.T) {
	old := diffProgram.Load()
	t.Cleanup(func() { diffProgram.Store(old) })
	UseDiffGit(filepath.Join(t.TempDir(), "no-git-here"), nil)
	if d, a, r, err := UnifiedCount(context.Background(), "f", []byte("a\n"), []byte("b\n"), "modified"); !errors.Is(err, ErrNoGit) || d != "" || a != 0 || r != 0 {
		t.Fatalf("a git that is not there: %q +%d -%d %v", d, a, r, err)
	}
	diffProgram.Store(nil)
	t.Setenv("PATH", t.TempDir())
	if _, _, _, err := UnifiedCount(context.Background(), "f", []byte("a\n"), []byte("b\n"), "modified"); !errors.Is(err, ErrNoGit) {
		t.Fatalf("no git on PATH: %v, want ErrNoGit", err)
	}
}

// Our counts are git's: the #457 lockfile, edits spread over files past the
// old table, a large file a third changed, a line that matches too often among
// unmatched ones (set aside, as git does), heavy edits of large files (past
// git's cost limit), long kept runs in files big enough for git's snake
// step, and the worst case.
func TestUnifiedCountMatchesGit(t *testing.T) {
	type pair struct {
		name string
		a, b []string
	}
	a, b := lockfileForty()
	cases := []pair{{"lockfile, 40 places", a, b}}
	for seed := range int64(6) {
		r := rand.New(rand.NewSource(seed))
		a := sourceLines(r, 1600+int(seed)*100)
		cases = append(cases, pair{"spread edits, seed " + strconv.Itoa(int(seed)), a, editLines(r, a, 0.3, 0.5)})
	}
	r := rand.New(rand.NewSource(7))
	big := sourceLines(r, 8000)
	cases = append(cases, pair{"8000 lines, a third changed", big, editLines(r, big, 0.33, 0.7)})
	cases = append(cases, pair{"a line matching often among unmatched ones",
		strings.SplitAfter("X\nX\nX\nR\nX\nX\nX\nX\n", "\n")[:8], strings.SplitAfter("R\nR\nR\nR\n", "\n")[:4]})
	for seed := range int64(4) {
		r := rand.New(rand.NewSource(100 + seed))
		a := sourceLines(r, 20000)
		cases = append(cases, pair{"20000 lines, heavy edits, seed " + strconv.Itoa(int(seed)), a, editLines(r, a, 0.6, 0.1)})
	}
	for seed := range int64(3) {
		a, b := snakeFixture(seed, 40000, 300, 60, 6)
		cases = append(cases, pair{"40000 lines, long kept runs, seed " + strconv.Itoa(int(seed)), a, b})
	}
	wa, wb := worstCase()
	cases = append(cases, pair{"256 KiB of four lines reshuffled", wa, wb})
	for _, c := range cases {
		_, added, removed, err := UnifiedCount(context.Background(), "f", []byte(strings.Join(c.a, "")), []byte(strings.Join(c.b, "")), "modified")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		ga, gr := gitNumstat(t, c.a, c.b)
		if added != ga || removed != gr {
			t.Errorf("%s: +%d -%d, git says +%d -%d", c.name, added, removed, ga, gr)
		}
	}
}

// lockEntry is one yarn.lock entry: its name line, three fields, and deps
// dependency lines, then a blank line: 6+deps lines.
func lockEntry(name string, i, deps int) []string {
	e := []string{
		fmt.Sprintf("%q:\n", name+"@^1.0.0"),
		fmt.Sprintf("  version \"1.%d.0\"\n", i%7),
		fmt.Sprintf("  resolved \"https://registry.yarnpkg.com/%s/-/%s-1.%d.0.tgz#%08x\"\n", name, name, i%7, uint32(i)*2654435761),
		fmt.Sprintf("  integrity sha512-%016x\n", i*40503),
		"  dependencies:\n",
	}
	for d := range deps {
		e = append(e, fmt.Sprintf("    dep-%d \"^%d.0.0\"\n", (i+d)%23, d%3+1))
	}
	return append(e, "\n")
}

// lockfileForty is the #457 case: a lockfile of about 6,000 lines, and the
// same file with 519 lines of new entries inserted in 40 places.
func lockfileForty() (a, b []string) {
	at := map[int][]string{}
	for p := range 40 {
		deps := 7 // 13 lines
		if p == 39 {
			deps = 6 // 12 lines: 39*13+12 = 519
		}
		at[10+p*22] = lockEntry(fmt.Sprintf("added-%d", p), 1000+p, deps)
	}
	for i := range 900 {
		if e, ok := at[i]; ok {
			b = append(b, e...)
		}
		e := lockEntry(fmt.Sprintf("pkg-%d", i), i, i%5)
		a = append(a, e...)
		b = append(b, e...)
	}
	return a, b
}

// editLines changes lines of a at random: each line is kept, removed,
// replaced or followed by a new one. A new line is unique when the dice say
// so, else drawn from the few lines a file repeats ("}", blank, ...).
func editLines(r *rand.Rand, a []string, pEdit, pUnique float64) []string {
	common := []string{"}\n", "\n", "\treturn nil\n", "\tif err != nil {\n", "\t}\n", "// x\n"}
	fresh := func(i int) string {
		if r.Float64() < pUnique {
			return fmt.Sprintf("new line %d %d\n", i, r.Int())
		}
		return common[r.Intn(len(common))]
	}
	var b []string
	for i, l := range a {
		if r.Float64() >= pEdit {
			b = append(b, l)
			continue
		}
		switch r.Intn(3) {
		case 0: // removed
		case 1:
			b = append(b, fresh(i))
		case 2:
			b = append(b, l, fresh(i))
		}
	}
	return b
}

// sourceLines is n lines shaped like a source file: most unique, many the
// same few.
func sourceLines(r *rand.Rand, n int) []string {
	common := []string{"}\n", "\n", "\treturn nil\n", "\tif err != nil {\n", "\t}\n"}
	a := make([]string, n)
	for i := range a {
		if r.Intn(3) == 0 {
			a[i] = common[r.Intn(len(common))]
		} else {
			a[i] = fmt.Sprintf("\tx%d := f(%d)\n", i, r.Intn(1000))
		}
	}
	return a
}

// worstCase is two 256 KiB files of the same four lines in random order.
func worstCase() (a, b []string) {
	r := rand.New(rand.NewSource(2))
	words := []string{"a\n", "b\n", "c\n", "d\n"}
	n := MaxFileDiff / 2
	a, b = make([]string, n), make([]string, n)
	for i := range n {
		a[i], b[i] = words[r.Intn(4)], words[r.Intn(4)]
	}
	return a, b
}

// gitNumstat is what git diff --no-index --numstat counts from a to b.
func gitNumstat(t *testing.T, a, b []string) (added, removed int) {
	t.Helper()
	dir := t.TempDir()
	pa, pb := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	if err := os.WriteFile(pa, []byte(strings.Join(a, "")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pb, []byte(strings.Join(b, "")), 0o644); err != nil {
		t.Fatal(err)
	}
	// git's own default diff, Myers, whatever any config says.
	cmd := exec.Command("git", "diff", "--no-index", "--numstat", "--diff-algorithm=myers", pa, pb)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) {
		t.Fatalf("git diff: %v", err)
	}
	f := strings.Fields(string(out))
	if len(f) < 2 {
		return 0, 0
	}
	added, err1 := strconv.Atoi(f[0])
	removed, err2 := strconv.Atoi(f[1])
	if err1 != nil || err2 != nil {
		t.Fatalf("git diff --numstat: %q", out)
	}
	return added, removed
}

// snakeFixture is n lines of a vocab of short lines, and the same with a
// few edits after every kept run of about keep lines: big enough (65,536
// lines to match) that git's cost limit passes 256, so its long-snake step
// (XDL_HEUR_MIN_COST) decides some splits.
func snakeFixture(seed int64, n, vocab, keep, edit int) (a, b []string) {
	r := rand.New(rand.NewSource(seed))
	line := func() string { return fmt.Sprintf("%d\n", r.Intn(vocab)) }
	for range n {
		a = append(a, line())
	}
	for i := 0; i < n; {
		k := keep/2 + r.Intn(keep)
		for j := 0; j < k && i < n; j++ {
			b = append(b, a[i])
			i++
		}
		e := 1 + r.Intn(edit)
		for j := 0; j < e && i < n; j++ {
			switch r.Intn(3) {
			case 0:
				i++
			case 1:
				b = append(b, line())
				i++
			case 2:
				b = append(b, line())
			}
		}
	}
	return a, b
}
