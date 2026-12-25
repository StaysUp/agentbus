package gatecheck

// What the gate's parts run, read from the go test commands a recording go
// saw (split_integration_test.go), and the count of each test's runs.

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// A Run is one go test the gate would start, as a recording go saw it.
type Run struct {
	Args []string // after "test"
}

// Plan is what a Run selects: its packages as written, its -run pattern
// ("" for every test), and whether it builds with -race and the integration
// tag, the way the gate must run every test.
type Plan struct {
	Pkgs  []string
	Run   string
	Gated bool
}

// valued are go test's flags the gate passes that take a value; boolean are
// those that take none. Any other flag is refused, so a new flag that could
// leave tests out (-skip, -short) cannot pass the check unread.
var valued = map[string]bool{"-tags": true, "-timeout": true, "-p": true, "-parallel": true, "-run": true, "-count": true}
var boolean = map[string]bool{"-race": true, "-v": true}

// PlanOf reads a go test's arguments.
func PlanOf(r Run) (Plan, error) {
	var p Plan
	race, integration := false, false
	for i := 0; i < len(r.Args); i++ {
		a := r.Args[i]
		if !strings.HasPrefix(a, "-") {
			p.Pkgs = append(p.Pkgs, a)
			continue
		}
		name, val, hasVal := strings.Cut(a, "=")
		switch {
		case boolean[name] && !hasVal:
			race = race || name == "-race"
			continue
		case !valued[name]:
			return Plan{}, fmt.Errorf("go test %s: the check does not know the flag %s", strings.Join(r.Args, " "), name)
		case !hasVal:
			if i+1 >= len(r.Args) {
				return Plan{}, fmt.Errorf("go test %s: %s has no value", strings.Join(r.Args, " "), name)
			}
			i++
			val = r.Args[i]
		}
		switch name {
		case "-run":
			p.Run = val
		case "-tags":
			for _, t := range strings.FieldsFunc(val, func(r rune) bool { return r == ',' || r == ' ' }) {
				integration = integration || t == "integration"
			}
		}
	}
	if len(p.Pkgs) == 0 {
		p.Pkgs = []string{"."}
	}
	p.Gated = race && integration
	return p, nil
}

// Listed reads go test -list's output for many packages into each package's
// top-level tests: a package's names come before its "ok" line, and a "?"
// line is a package with no test files.
func Listed(out []byte) map[string][]string {
	tests := map[string][]string{}
	var names []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		f := strings.Fields(l)
		switch {
		case len(f) >= 2 && f[0] == "ok":
			tests[f[1]] = names
			names = nil
		case len(f) >= 2 && f[0] == "?":
			names = nil
		case runnable.MatchString(l):
			names = append(names, l)
		}
	}
	return tests
}

var runnable = regexp.MustCompile(`^(Test|Example|Fuzz)[\p{L}\p{Nd}_]*$`)

// Count says, for each test of tests (package import path to its top-level
// names), how many of the plans run it with -race and the integration tag,
// and returns one line for each test not run exactly once. resolve gives the
// import paths a plan's packages name (./... is many).
func Count(tests map[string][]string, plans []Plan, resolve func([]string) ([]string, error)) ([]string, error) {
	type sel struct {
		pkgs map[string]bool
		run  *regexp.Regexp
	}
	var sels []sel
	for _, p := range plans {
		if !p.Gated {
			continue
		}
		paths, err := resolve(p.Pkgs)
		if err != nil {
			return nil, err
		}
		s := sel{pkgs: map[string]bool{}}
		for _, path := range paths {
			s.pkgs[path] = true
		}
		if p.Run != "" {
			// go test -run matches a top-level name against the pattern's
			// first /-separated element. The gate's patterns have no /.
			if strings.Contains(p.Run, "/") {
				return nil, fmt.Errorf("-run %q: the check reads no subtest patterns", p.Run)
			}
			re, err := regexp.Compile(p.Run)
			if err != nil {
				return nil, fmt.Errorf("-run %q: %v", p.Run, err)
			}
			s.run = re
		}
		sels = append(sels, s)
	}
	var problems []string
	pkgs := make([]string, 0, len(tests))
	for pkg := range tests {
		pkgs = append(pkgs, pkg)
	}
	sort.Strings(pkgs)
	for _, pkg := range pkgs {
		for _, name := range tests[pkg] {
			n := 0
			for _, s := range sels {
				if s.pkgs[pkg] && (s.run == nil || s.run.MatchString(name)) {
					n++
				}
			}
			if n != 1 {
				problems = append(problems, fmt.Sprintf("%s %s runs %d times with -race and the integration tag, want once", pkg, name, n))
			}
		}
	}
	return problems, nil
}

// The check fails on each way a test can go unrun or run twice: a package no
// part names, a test no group's pattern selects, a test two parts select, a
// part without -race or the integration tag, and a flag it cannot read.
func TestCountFindsTestsRunOtherThanOnce(t *testing.T) {
	tests := Listed([]byte("TestA\nTestAB\nok  \tm/grouped\t0.1s\nTestC\nok  \tm/rest\t0.1s\n?   \tm/none\t[no test files]\nTestN\nok  \tm/new\t0.1s\n"))
	if len(tests) != 3 || len(tests["m/grouped"]) != 2 || len(tests["m/new"]) != 1 {
		t.Fatalf("Listed = %v", tests)
	}
	resolve := func(pkgs []string) ([]string, error) {
		if len(pkgs) == 1 && pkgs[0] == "./..." {
			return []string{"m/grouped", "m/rest", "m/none", "m/new"}, nil
		}
		return pkgs, nil
	}
	plan := func(args ...string) Plan {
		t.Helper()
		p, err := PlanOf(Run{Args: args})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	g := []string{"-race", "-tags", "integration", "-timeout", "40m", "-p", "4", "-parallel", "2"}
	whole := plan(append(g, "./...")...)
	split := []Plan{
		plan(append(g, "m/rest", "m/new")...),
		plan(append(g, "-run", "^(TestA)$", "m/grouped")...),
		plan(append(g, "-run", "^(TestAB)$", "m/grouped")...),
		plan("-tags", "integration", "-count=1", "-run", "^TestC$", "m/rest"), // no -race: not counted
	}
	for name, c := range map[string]struct {
		plans []Plan
		want  []string
	}{
		"gate":       {[]Plan{whole}, nil},
		"split":      {split, nil},
		"new pkg":    {split[1:], []string{"m/new TestN runs 0", "m/rest TestC runs 0"}},
		"new test":   {[]Plan{split[0], split[1]}, []string{"m/grouped TestAB runs 0"}},
		"twice":      {append(split, whole), []string{"m/grouped TestA runs 2", "m/grouped TestAB runs 2", "m/new TestN runs 2", "m/rest TestC runs 2"}},
		"unanchored": {[]Plan{split[0], plan(append(g, "-run", "TestA", "m/grouped")...), split[2]}, []string{"m/grouped TestAB runs 2"}},
		"no tag":     {[]Plan{plan("-race", "./...")}, []string{"m/grouped TestA runs 0", "m/grouped TestAB runs 0", "m/new TestN runs 0", "m/rest TestC runs 0"}},
	} {
		got, err := Count(tests, c.plans, resolve)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(got) != len(c.want) {
			t.Errorf("%s: %d problems, want %d:\n%s", name, len(got), len(c.want), strings.Join(got, "\n"))
			continue
		}
		for i := range got {
			if !strings.HasPrefix(got[i], c.want[i]+" times") {
				t.Errorf("%s: problem %q, want %q", name, got[i], c.want[i])
			}
		}
	}
	for _, args := range [][]string{{"-race", "-skip", "TestA", "./..."}, {"-short", "./..."}, {"-run"}} {
		if _, err := PlanOf(Run{Args: args}); err == nil {
			t.Errorf("go test %v: the check read it, want it refused", args)
		}
	}
}

// read is a file of the repository, by its path from the root.
func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
