package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

type key struct{ pkg, test string }

// result is a test that ended, or one still running when its package ended.
type result struct {
	pkg, test string
	seconds   float64
	failed    bool
	output    string // a failed test's output, without the === lines
}

// report follows the events of one go test run. A test's output is kept
// until it ends, and only a failed test's output is kept after that.
type report struct {
	out    io.Writer
	module string

	started map[key]time.Time
	output  map[key]*strings.Builder

	tests    []result // top-level tests that ended
	failed   []result // failed tests, subtests too, in the order they failed
	stuck    []result // tests still running when their package ended
	packages []result // packages that ran tests
}

func newReport(out io.Writer, module string) *report {
	return &report{out: out, module: module, started: map[key]time.Time{}, output: map[key]*strings.Builder{}}
}

func (r *report) add(e event) {
	k := key{e.Package, e.Test}
	switch e.Action {
	case "build-output":
		fmt.Fprint(r.out, e.Output)
	case "run":
		r.started[k] = e.Time
	case "output":
		b := r.output[k]
		if b == nil {
			b = &strings.Builder{}
			r.output[k] = b
		}
		b.WriteString(e.Output)
	case "pass", "fail", "skip":
		if e.Test == "" {
			r.endPackage(e)
			return
		}
		res := result{pkg: e.Package, test: e.Test, seconds: e.Elapsed, failed: e.Action == "fail"}
		if res.failed {
			res.output = testLines(r.output[k])
			r.failed = append(r.failed, res)
		}
		if !strings.Contains(e.Test, "/") {
			r.tests = append(r.tests, res)
		}
		delete(r.output, k)
		delete(r.started, k)
	}
}

// endPackage prints what plain go test prints for a package: its failed
// tests' output, then the package's own lines (ok, FAIL, a panic).
func (r *report) endPackage(e event) {
	for _, f := range r.failed {
		if f.pkg == e.Package {
			fmt.Fprint(r.out, f.output)
		}
	}
	for k, at := range r.started {
		if k.pkg != e.Package {
			continue
		}
		// The -timeout panic is in the output of a test still running.
		fmt.Fprint(r.out, testLines(r.output[k]))
		r.stuck = append(r.stuck, result{pkg: k.pkg, test: k.test, seconds: e.Time.Sub(at).Seconds()})
		delete(r.started, k)
		delete(r.output, k)
	}
	sort.SliceStable(r.stuck, func(i, j int) bool { return r.stuck[i].seconds > r.stuck[j].seconds })
	pk := key{e.Package, ""}
	if b := r.output[pk]; b != nil {
		for _, line := range strings.SplitAfter(b.String(), "\n") {
			if line != "PASS\n" && line != "" {
				fmt.Fprint(r.out, line)
			}
		}
		delete(r.output, pk)
	}
	if e.Action != "skip" {
		r.packages = append(r.packages, result{pkg: e.Package, seconds: e.Elapsed, failed: e.Action == "fail"})
	}
}

// testLines is a test's output as plain go test shows a failure: without
// the === RUN, PAUSE, CONT and NAME lines that -json adds.
func testLines(b *strings.Builder) string {
	if b == nil {
		return ""
	}
	var out strings.Builder
	for _, line := range strings.SplitAfter(b.String(), "\n") {
		if !strings.HasPrefix(line, "=== ") {
			out.WriteString(line)
		}
	}
	return out.String()
}

func (r *report) name(pkg string) string {
	if r.module == "" {
		return pkg
	}
	if pkg == r.module {
		return "."
	}
	return strings.TrimPrefix(pkg, r.module+"/")
}

// slowest is the n longest top-level tests, longest first.
func (r *report) slowest(n int) []result {
	s := append([]result(nil), r.tests...)
	sort.SliceStable(s, func(i, j int) bool { return s[i].seconds > s[j].seconds })
	return s[:min(n, len(s))]
}

func (r *report) failedTop() []result {
	var out []result
	for _, f := range r.failed {
		if !strings.Contains(f.test, "/") {
			out = append(out, f)
		}
	}
	return out
}

func (r *report) writeText(w io.Writer, top int) {
	if len(r.stuck) > 0 {
		fmt.Fprintln(w, "\nStill running when their package ended (a timeout names these; the slowest are below):")
		for _, s := range r.stuck {
			fmt.Fprintf(w, "  %7.1fs  %s  %s\n", s.seconds, r.name(s.pkg), s.test)
		}
	}
	if s := r.slowest(top); len(s) > 0 {
		fmt.Fprintf(w, "\nSlowest %d tests:\n", len(s))
		for _, t := range s {
			fmt.Fprintf(w, "  %7.1fs  %s  %s\n", t.seconds, r.name(t.pkg), t.test)
		}
	}
}

// maxOutput is how much of one failed test's output goes in the job summary,
// from its end. GitHub takes at most 1 MiB of summary per step; the whole
// output stays in the log above and in the -json file.
const maxOutput = 8 * 1024

func (r *report) writeSummary(w io.Writer, top int) {
	failed := r.failedTop()
	switch {
	case len(failed) > 0 || len(r.stuck) > 0:
		fmt.Fprintf(w, "### Tests: %d failed, %d still running when their package ended\n\n", len(failed), len(r.stuck))
	default:
		fmt.Fprintf(w, "### Tests: %d passed\n\n", len(r.tests))
	}
	for _, f := range failed {
		out := f.output
		if len(out) > maxOutput {
			out = "…\n" + out[len(out)-maxOutput:]
		}
		fmt.Fprintf(w, "<details><summary><code>%s</code> in <code>%s</code>, %.1fs</summary>\n\n```\n%s\n```\n</details>\n\n",
			f.test, r.name(f.pkg), f.seconds, strings.ReplaceAll(out, "```", "'''"))
	}
	if len(r.stuck) > 0 {
		fmt.Fprint(w, "#### Still running when their package ended\n\nA timeout names these, which are not always the slow ones.\n\n")
		table(w, r.stuck, r.name)
	}
	if s := r.slowest(top); len(s) > 0 {
		fmt.Fprintf(w, "#### Slowest %d tests\n\n", len(s))
		table(w, s, r.name)
	}
	if len(r.packages) > 0 {
		p := append([]result(nil), r.packages...)
		sort.SliceStable(p, func(i, j int) bool { return p[i].seconds > p[j].seconds })
		fmt.Fprintln(w, "#### Packages\n\n| Package | Time | |\n|---|---:|---|")
		for _, x := range p {
			mark := ""
			if x.failed {
				mark = "FAIL"
			}
			fmt.Fprintf(w, "| `%s` | %.1fs | %s |\n", r.name(x.pkg), x.seconds, mark)
		}
		fmt.Fprintln(w)
	}
}

func table(w io.Writer, rows []result, name func(string) string) {
	fmt.Fprintln(w, "| Test | Package | Time |\n|---|---|---:|")
	for _, t := range rows {
		fmt.Fprintf(w, "| `%s` | `%s` | %.1fs |\n", t.test, name(t.pkg), t.seconds)
	}
	fmt.Fprintln(w)
}
