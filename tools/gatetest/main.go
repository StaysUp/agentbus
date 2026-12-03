// Command gatetest runs the gate's tests and says where their time went
// (#195):
//
//	go run ./tools/gatetest test [-json FILE] [-top N] -- FLAGS PACKAGES
//
// test runs `go test -json` with the flags and packages given and prints what
// plain `go test` prints: a line per package and the output of each failed
// test. Then it lists the slowest tests. A package that ends with tests still
// running (the -timeout panic) also names those tests and how long each had
// run, since a timeout lists whatever was running at that moment, which is
// often not what was slow. Under GitHub Actions the same report goes to the
// job summary. -json keeps every event in FILE. It exits with go test's status.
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
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gatetest:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: gatetest test [-json FILE] [-top N] -- FLAGS PACKAGES")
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
