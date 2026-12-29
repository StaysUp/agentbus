package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Each name is in exactly one group, including names one of which is the
// start of another (an unanchored pattern would select TestA in TestAB's
// group too).
func TestEveryTestInExactlyOneGroup(t *testing.T) {
	names := []string{"TestA", "TestAB", "TestA_B", "TestXProc", "TestXProcWall", "ExampleA", "FuzzA"}
	for i := 0; i < 200; i++ {
		names = append(names, fmt.Sprintf("TestGen%d", i))
	}
	for n := 1; n <= 8; n++ {
		if p := Check(names, n); len(p) > 0 {
			t.Errorf("n=%d: %s", n, strings.Join(p, "\n"))
		}
		total := 0
		for g := 1; g <= n; g++ {
			total += len(Members(names, n, g))
		}
		if total != len(names) {
			t.Errorf("n=%d: the groups hold %d tests, want %d", n, total, len(names))
		}
	}
}

// A pattern selects exactly its names: quoted, anchored, and none when the
// group is empty.
func TestPatternQuotesAndAnchors(t *testing.T) {
	p := Check([]string{"TestA", "Test(B"}, 2)
	if len(p) != 0 {
		t.Fatalf("names with pattern characters are quoted: %v", p)
	}
	re := regexp.MustCompile(Pattern([]string{"TestA"}))
	if re.MatchString("TestAB") || !re.MatchString("TestA") {
		t.Errorf("pattern %q is not anchored to the whole name", re)
	}
	if regexp.MustCompile(Pattern(nil)).MatchString("TestA") {
		t.Error("the empty group's pattern selects a test")
	}
}

func TestNames(t *testing.T) {
	out := "TestA\nTestΩ\nExampleB\nFuzzC\nBenchmarkD\nok  \tgithub.com/staysup/agentbus/cmd/agentbus\t0.5s\n"
	names := Names([]byte(out))
	got := strings.Join(names, ",")
	if got != "TestA,TestΩ,ExampleB,FuzzC" {
		t.Errorf("Names = %s", got)
	}
	if p := Check(names, 3); len(p) > 0 {
		t.Error(strings.Join(p, "\n"))
	}
}

// Names lists a name two packages share once, and Empty names a package
// that lists no test of its own, so a mistake in GROUPED fails the check.
func TestNamesOfManyPackages(t *testing.T) {
	out := []byte("TestA\nTestB\nok  \tm/one\t0.1s\nTestA\nok  \tm/two\t0.1s\nok  \tm/none\t0.1s\n?   \tm/nofiles\t[no test files]\n")
	if got := strings.Join(Names(out), ","); got != "TestA,TestB" {
		t.Errorf("Names = %s", got)
	}
	if got := strings.Join(Empty(out), ","); got != "m/none,m/nofiles" {
		t.Errorf("Empty = %s", got)
	}
}

// CI runs every group the Makefile's TEST_GROUPS names, each once, on both
// systems (ci.yml on Linux, macos.yml on macOS): a group CI does not run
// would leave its tests in no group.
func TestCIRunsEveryGroup(t *testing.T) {
	mk := read(t, "Makefile")
	m := regexp.MustCompile(`(?m)^TEST_GROUPS := (\d+)$`).FindStringSubmatch(mk)
	if m == nil {
		t.Fatal("the Makefile sets no TEST_GROUPS")
	}
	n, _ := strconv.Atoi(m[1])
	var want []string
	for g := 1; g <= n; g++ {
		want = append(want, strconv.Itoa(g))
	}
	ci := read(t, ".github/workflows/ci.yml")
	lists := regexp.MustCompile(`(?m)^\s*group: \[([0-9, ]+)\]`).FindAllStringSubmatch(ci, -1)
	if len(lists) != 1 {
		t.Fatalf("ci.yml has %d group matrices, want one (Ubuntu's)", len(lists))
	}
	if got := strings.Join(strings.Fields(strings.ReplaceAll(lists[0][1], ",", " ")), ","); got != strings.Join(want, ",") {
		t.Errorf("ci.yml's Ubuntu matrix runs groups %s, want %s (TEST_GROUPS)", got, strings.Join(want, ","))
	}
	// macOS runs the groups one after another in one job: its loop reads
	// TEST_GROUPS, so it cannot drift.
	mac := read(t, ".github/workflows/macos.yml")
	if strings.Count(mac, "run: make gate-groups\n") != 1 {
		t.Error("macos.yml should run make gate-groups once")
	}
	if strings.Count(ci, "run: make gate-group G=${{ matrix.group }}\n") != 1 {
		t.Error("ci.yml should run make gate-group once, for each group of its matrix")
	}
	for name, text := range map[string]string{"ci.yml": ci, "macos.yml": mac} {
		if n := strings.Count(text, "run: make gate-rest\n"); n != 1 {
			t.Errorf("%s runs make gate-rest %d times, want once", name, n)
		}
	}
}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
