// Command testgroups splits one package's tests into n groups, so CI can run
// each group as its own go test, with its own -timeout. A package whose tests
// together run near the limit then cannot reach it (2026-12-14: cmd/agentbus
// passed 40 minutes on a macOS runner, with no test failing).
//
// A test's group is a hash of its name, as temporal's test shards do
// (tests/testcore/test_env.go, checkTestShard), so every test is in exactly
// one group by construction, and a new test needs no list to be edited.
//
//	go run ./tools/testgroups -n 3 -g 1 -tags integration ./cmd/agentbus
//
// prints group 1's -run pattern. With -check instead of -g it lists the
// package's tests and fails unless each matches exactly one group's pattern.
package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
)

func main() {
	n := flag.Int("n", 0, "how many groups")
	g := flag.Int("g", 0, "the group to print the -run pattern of, 1 to n")
	check := flag.Bool("check", false, "check that every test is in exactly one group")
	tags := flag.String("tags", "", "build tags, passed to go test -list")
	flag.Parse()
	if *n < 1 || flag.NArg() != 1 || (*check == (*g != 0)) || (!*check && (*g < 1 || *g > *n)) {
		fmt.Fprintln(os.Stderr, "usage: testgroups -n N (-g G | -check) [-tags TAGS] PACKAGE")
		os.Exit(2)
	}
	names, err := list(flag.Arg(0), *tags)
	if err != nil {
		fmt.Fprintf(os.Stderr, "testgroups: %v\n", err)
		os.Exit(1)
	}
	if len(names) == 0 {
		fmt.Fprintf(os.Stderr, "testgroups: %s lists no tests\n", flag.Arg(0))
		os.Exit(1)
	}
	if *check {
		problems := Check(names, *n)
		for _, p := range problems {
			fmt.Fprintln(os.Stderr, p)
		}
		if len(problems) > 0 {
			os.Exit(1)
		}
		fmt.Printf("testgroups: each of the %d tests of %s is in exactly one of %d groups\n", len(names), flag.Arg(0), *n)
		return
	}
	fmt.Println(Pattern(Members(names, *n, *g)))
}

// list is the package's top-level tests, examples and fuzz targets, the names
// go test -run selects among, as go test -list prints them. With -race, as
// the gate runs them: a file built only under race still has its tests listed.
func list(pkg, tags string) ([]string, error) {
	args := []string{"test", "-race", "-list", "."}
	if tags != "" {
		args = append(args, "-tags", tags)
	}
	cmd := exec.Command("go", append(args, pkg)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go test -list %s failed: %s", pkg, strings.TrimSpace(stderr.String()))
	}
	return Names(out), nil
}

// A Go identifier may hold any letter or digit, so a test may be TestΩ.
var runnable = regexp.MustCompile(`^(Test|Example|Fuzz)[\p{L}\p{Nd}_]*$`)

// Names picks the names -run selects among out of go test -list's output.
// Benchmarks run only with -bench, which the gate never passes.
func Names(out []byte) []string {
	var names []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); runnable.MatchString(l) {
			names = append(names, l)
		}
	}
	return names
}

// Group is the group of a test, 1 to n.
func Group(name string, n int) int {
	h := fnv.New32a()
	h.Write([]byte(name))
	return int(h.Sum32()%uint32(n)) + 1
}

// Members is the tests of group g, sorted.
func Members(names []string, n, g int) []string {
	var in []string
	for _, name := range names {
		if Group(name, n) == g {
			in = append(in, name)
		}
	}
	sort.Strings(in)
	return in
}

// Pattern is the -run pattern that selects exactly these top-level tests,
// with their subtests. Anchored, so TestA does not select TestAB. With no
// test it selects none.
func Pattern(names []string) string {
	if len(names) == 0 {
		return "^$"
	}
	q := make([]string, len(names))
	for i, name := range names {
		q[i] = regexp.QuoteMeta(name)
	}
	return "^(" + strings.Join(q, "|") + ")$"
}

// Check says, for each test the n patterns do not select exactly once, which
// groups select it. It compiles the patterns as go test does, so it checks
// what CI runs, not the hash alone.
func Check(names []string, n int) []string {
	pats := make([]*regexp.Regexp, n)
	for g := 1; g <= n; g++ {
		pats[g-1] = regexp.MustCompile(Pattern(Members(names, n, g)))
	}
	var problems []string
	for _, name := range names {
		var in []int
		for g, p := range pats {
			if p.MatchString(name) {
				in = append(in, g+1)
			}
		}
		if len(in) != 1 {
			problems = append(problems, fmt.Sprintf("%s is in %d groups %v, want exactly one", name, len(in), in))
		}
	}
	return problems
}
