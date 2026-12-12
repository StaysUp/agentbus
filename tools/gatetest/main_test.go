package main

import (
	"os"
	"strings"
	"testing"
)

// testdata/timeout.json is real `go test -json -timeout 1s ./...` output
// (Go 1.27) of a module with three packages: a has a passing, a failing (by
// a subtest) and a slow test; b has a quick test and one that sleeps past the
// timeout; c has no tests.
func readFixture(t *testing.T) (*report, string) {
	t.Helper()
	f, err := os.Open("testdata/timeout.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out strings.Builder
	r := newReport(&out, "example.com/m")
	if err := r.read(f); err != nil {
		t.Fatal(err)
	}
	return r, out.String()
}

func TestPrintsWhatPlainGoTestPrints(t *testing.T) {
	_, out := readFixture(t)
	for _, want := range []string{
		"a_test.go:11: wrong answer\n--- FAIL: TestBroken/inner",
		"--- FAIL: TestBroken (",
		"FAIL\texample.com/m/a\t0.307s\n",
		"?   \texample.com/m/c\t[no test files]\n",
		// The timeout's panic is in the output of the test still running.
		"panic: test timed out after 1s\n\trunning tests:\n\t\tTestHangs (1s)\n",
		"FAIL\texample.com/m/b\t1.010s\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	// Passing tests print nothing, and -json's own lines are left out.
	for _, unwanted := range []string{"TestFast", "TestSlow", "TestQuick", "=== RUN", "\nPASS\n"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("%q printed:\n%s", unwanted, out)
		}
	}
}

func TestNamesTheSlowAndTheStillRunning(t *testing.T) {
	r, _ := readFixture(t)

	if len(r.stuck) != 1 || r.stuck[0].test != "TestHangs" || r.stuck[0].pkg != "example.com/m/b" {
		t.Fatalf("still running: %+v, want TestHangs in b", r.stuck)
	}
	if s := r.stuck[0].seconds; s < 0.9 || s > 1.2 {
		t.Errorf("TestHangs ran %.2fs at the timeout, want about 1s", s)
	}

	slow := r.slowest(2)
	if len(slow) != 2 || slow[0].test != "TestSlow" {
		t.Fatalf("slowest: %+v, want TestSlow first", slow)
	}
	// Subtests are not ranked; their parent is.
	for _, x := range r.tests {
		if strings.Contains(x.test, "/") {
			t.Errorf("subtest %s ranked", x.test)
		}
	}
	if f := r.failedTop(); len(f) != 1 || f[0].test != "TestBroken" {
		t.Errorf("failed: %+v, want TestBroken", f)
	}

	var text strings.Builder
	r.writeText(&text, 3)
	for _, want := range []string{
		"Still running when their package ended",
		"      1.0s  b  TestHangs\n",
		"Slowest 3 tests:\n      0.3s  a  TestSlow\n",
	} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("missing %q in:\n%s", want, text.String())
		}
	}

	var md strings.Builder
	r.writeSummary(&md, 3)
	for _, want := range []string{
		"### Tests: 1 failed, 1 still running when their package ended",
		"<summary><code>TestBroken</code> in <code>a</code>",
		"| `TestHangs` | `b` | 1.0s |",
		"| `TestSlow` | `a` | 0.3s |",
		"| `b` | 1.0s | FAIL |",
	} {
		if !strings.Contains(md.String(), want) {
			t.Errorf("missing %q in:\n%s", want, md.String())
		}
	}
	if strings.Contains(md.String(), "`c`") {
		t.Errorf("a package with no tests is listed:\n%s", md.String())
	}
}

func TestLinesThatAreNotEventsPassThrough(t *testing.T) {
	var out strings.Builder
	r := newReport(&out, "")
	in := "# example.com/m/a\nvet: a_test.go:3: undefined: x\n" +
		`{"Action":"build-output","ImportPath":"example.com/m/a [example.com/m/a.test]","Output":"a_test.go:3:2: undefined: x\n"}` + "\n"
	if err := r.read(strings.NewReader(in)); err != nil {
		t.Fatal(err)
	}
	if out.String() != "# example.com/m/a\nvet: a_test.go:3: undefined: x\na_test.go:3:2: undefined: x\n" {
		t.Errorf("got %q", out.String())
	}
}

func TestOnlyMarkdownNoTestReadsSkipsTheTests(t *testing.T) {
	for _, c := range []struct {
		paths []string
		tests bool
	}{
		{[]string{"CHANGELOG.md"}, false},
		{[]string{"CHANGELOG.md", "SECURITY.md", "tools/budgetcheck/README.md"}, false},
		{[]string{"changes/doctor.added.md"}, false},
		{nil, true},
		// cmd/agentbus/listen_test.go reads README.md.
		{[]string{"README.md"}, true},
		{[]string{"CHANGELOG.md", "README.md"}, true},
		{[]string{"docs/guide.md"}, true},
		{[]string{"cockpit/README.md"}, true},
		{[]string{"adapter/openai/testdata/case.md"}, true},
		{[]string{"CHANGELOG.md", "cmd/agentbus/main.go"}, true},
		{[]string{"go.sum"}, true},
		{[]string{"Makefile"}, true},
		{[]string{"install.sh"}, true},
		{[]string{"packaging/srt/package.json"}, true},
		{[]string{".github/workflows/ci.yml"}, true},
		{[]string{"LICENSE"}, true},
	} {
		if got, why := testsRead(c.paths); got != c.tests {
			t.Errorf("%v: tests=%t (%s), want %t", c.paths, got, why, c.tests)
		}
	}
}

// git diff -z separates paths with NUL and quotes none, so a path with a
// space, a quote or a non-ASCII letter comes through as it is.
func TestChangedPathsSplitsOnNUL(t *testing.T) {
	got := changedPaths([]byte("CHANGELOG.md\x00docs/caf\u00e9 notes.md\x00a \"b\".md\x00"))
	want := []string{"CHANGELOG.md", "docs/caf\u00e9 notes.md", `a "b".md`}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("%q, want %q", got, want)
	}
	if got := changedPaths(nil); len(got) != 0 {
		t.Fatalf("%q from no output", got)
	}
}
