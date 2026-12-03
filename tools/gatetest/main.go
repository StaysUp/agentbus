// Command gatetest runs the gate's tests and says where their time went
// (#195). It has two parts:
//
//	go run ./tools/gatetest test [-json FILE] [-top N] -- FLAGS PACKAGES
//	go run ./tools/gatetest changed BASE HEAD
//
// test runs `go test -json` with the flags and packages given and prints what
// plain `go test` prints: a line per package and the output of each failed
// test. Then it lists the slowest tests. A package that ends with tests still
// running (the -timeout panic) also names those tests and how long each had
// run, since a timeout lists whatever was running at that moment, which is
// often not what was slow. Under GitHub Actions the same report goes to the
// job summary. -json keeps every event in FILE. It exits with go test's status.
//
// changed lists the paths that differ between the revisions BASE and HEAD
// and prints tests=true when the gate's tests read any of them, tests=false
// when none, in the form $GITHUB_OUTPUT takes. A rename is read as the
// delete and the add (git diff --no-renames), so a file a test reads cannot
// be moved out of the way unseen. When it cannot tell, it fails, and CI then
// runs the tests.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "test":
		var code int
		code, err = runTest(os.Args[2:], os.Stdout)
		if err == nil {
			os.Exit(code)
		}
	case "changed":
		err = runChanged(os.Args[2:], os.Stdout, os.Stderr)
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gatetest:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: gatetest test [-json FILE] [-top N] -- FLAGS PACKAGES\n       gatetest changed BASE HEAD")
	os.Exit(2)
}

func runTest(args []string, stdout io.Writer) (int, error) {
	fs := flag.NewFlagSet("gatetest test", flag.ContinueOnError)
	jsonOut := fs.String("json", "", "also write every test event to this file")
	top := fs.Int("top", 20, "how many of the slowest tests to list")
	if err := fs.Parse(args); err != nil {
		return 0, err
	}

	cmd := exec.Command("go", append([]string{"test", "-json"}, fs.Args()...)...)
	cmd.Stderr = os.Stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	var events io.Reader = pipe
	if *jsonOut != "" {
		f, err := os.Create(*jsonOut)
		if err != nil {
			return 0, err
		}
		defer f.Close()
		events = io.TeeReader(pipe, f)
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	r := newReport(stdout, modulePath())
	if err := r.read(events); err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return 0, err
	}
	code := 0
	if err := cmd.Wait(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return 0, err
		}
		code = max(exit.ExitCode(), 1)
	}

	r.writeText(stdout, *top)
	if path := os.Getenv("GITHUB_STEP_SUMMARY"); path != "" {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return 0, err
		}
		r.writeSummary(f, *top)
		if err := f.Close(); err != nil {
			return 0, err
		}
	}
	return code, nil
}

// modulePath is the module named by go.mod in the working folder, or "".
// The report names packages without it.
func modulePath() string {
	b, err := os.ReadFile("go.mod")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.Trim(strings.TrimSpace(rest), `"`)
		}
	}
	return ""
}

func runChanged(args []string, stdout, stderr io.Writer) error {
	if len(args) != 2 {
		return errors.New("changed takes two revisions: BASE HEAD")
	}
	out, err := exec.Command("git", "diff", "-z", "--no-renames", "--name-only", args[0], args[1], "--").Output()
	if err != nil {
		return fmt.Errorf("git diff %s %s: %w", args[0], args[1], err)
	}
	read, why := testsRead(changedPaths(out))
	fmt.Fprintln(stderr, why)
	fmt.Fprintf(stdout, "tests=%t\n", read)
	return nil
}

// changedPaths splits git diff -z --name-only's output: each path as it is,
// with no quoting of an unusual name.
func changedPaths(out []byte) []string {
	var paths []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

// testsRead reports whether the gate's tests read any of paths, and why.
// Only Markdown is left out, and not all of it: a test reads README.md
// (cmd/agentbus/listen_test.go), docs/ is the guide the binary serves, and a
// file under testdata/ or cockpit/ is test input or the cockpit. Anything else
// may be code, built into the binary, or read by a test (install.sh,
// packaging/, the workflows, the Makefile), so it runs the tests. No paths at
// all runs them too.
func testsRead(paths []string) (bool, string) {
	if len(paths) == 0 {
		return true, "no changed files listed, so the tests run"
	}
	for _, p := range paths {
		if !strings.HasSuffix(p, ".md") || p == "README.md" ||
			strings.HasPrefix(p, "docs/") || strings.HasPrefix(p, "cockpit/") ||
			strings.HasPrefix(p, "testdata/") || strings.Contains(p, "/testdata/") {
			return true, fmt.Sprintf("%s changed, so the tests run", p)
		}
	}
	return false, fmt.Sprintf("only Markdown no test reads changed (%s), so the tests do not run; main runs them", strings.Join(paths, ", "))
}

// event is one line of `go test -json` (cmd/test2json). A build-output
// event (Go 1.24) carries a compiler message in Output.
type event struct {
	Time    time.Time
	Action  string
	Package string
	Test    string
	Elapsed float64
	Output  string
}

func (r *report) read(in io.Reader) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		var e event
		if len(line) == 0 || line[0] != '{' || json.Unmarshal(line, &e) != nil {
			fmt.Fprintf(r.out, "%s\n", line)
			continue
		}
		r.add(e)
	}
	return sc.Err()
}
