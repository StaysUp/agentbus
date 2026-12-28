//go:build integration

package gatecheck

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// recordingGo stands in for go on the PATH of a make run. It writes each go
// test it is asked for to $GATECHECK_LOG, one per line with its arguments
// split by \037, and runs none; go vet and go build do nothing. Everything
// else, and go test -list (tools/testgroups reads the tests with it), is the
// real go's, and -list's output is kept by its arguments, so the groups'
// several lists build the test binaries once. go run is a build and then the
// program: the real go run puts its own bin folder first on the program's
// PATH, and testgroups would list with the real go each time (go 1.27.5).
const recordingGo = `#!/bin/sh
if [ "$1" = test ]; then
	for a in "$@"; do
		if [ "$a" = -list ]; then
			key=$(printf '%s\037' "$@" | cksum | tr ' ' _)
			if [ ! -f "$GATECHECK_LISTS/$key" ]; then
				"$GATECHECK_REAL_GO" "$@" > "$GATECHECK_LISTS/$key.tmp" || exit $?
				mv "$GATECHECK_LISTS/$key.tmp" "$GATECHECK_LISTS/$key"
			fi
			exec cat "$GATECHECK_LISTS/$key"
		fi
	done
	shift
	{ printf '%s\037' "$@"; printf '\n'; } >> "$GATECHECK_LOG"
	exit 0
fi
case "$1" in
vet|build) exit 0;;
run)
	prog="$GATECHECK_LISTS/$(printf %s "$2" | cksum | tr ' ' _).prog"
	[ -f "$prog" ] || "$GATECHECK_REAL_GO" build -o "$prog" "$2" || exit $?
	shift 2
	exec "$prog" "$@";;
esac
exec "$GATECHECK_REAL_GO" "$@"
`

// CI's parts together run every test of the module exactly once with -race
// and the integration tag, and so does make gate on one machine. The test
// runs the real targets (gate-rest and each gate-group, as ci.yml's jobs do,
// and gate) with a go that records the go test commands instead of running
// them, and counts each test the module lists against them. A new package
// that no part names, or a test no group's pattern selects, fails here.
func TestEveryTestRunsOnceAcrossTheParts(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make is not installed")
	}
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go is not on the PATH")
	}
	if realGo, err = filepath.Abs(realGo); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^TEST_GROUPS := (\d+)$`).FindStringSubmatch(read(t, "Makefile"))
	if m == nil {
		t.Fatal("the Makefile sets no TEST_GROUPS")
	}
	groups, _ := strconv.Atoi(m[1])

	bin, lists := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(recordingGo), 0o755); err != nil {
		t.Fatal(err)
	}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "MAKEFLAGS", "MFLAGS", "MAKELEVEL", "PATH": // an outer make's -n or -k must not reach these
		default:
			env = append(env, kv)
		}
	}
	env = append(env, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"GATECHECK_REAL_GO="+realGo, "GATECHECK_LISTS="+lists)

	record := func(target ...string) []Plan {
		t.Helper()
		log := filepath.Join(t.TempDir(), "log")
		cmd := exec.Command("make", append([]string{"--no-print-directory"}, target...)...)
		cmd.Dir = root
		cmd.Env = append(env, "GATECHECK_LOG="+log)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("make %s: %v\n%s", strings.Join(target, " "), err, out)
		}
		b, err := os.ReadFile(log)
		if err != nil {
			t.Fatalf("make %s ran no go test: %v", strings.Join(target, " "), err)
		}
		var plans []Plan
		for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
			p, err := PlanOf(Run{Args: strings.Split(strings.TrimSuffix(line, "\037"), "\037")})
			if err != nil {
				t.Fatalf("make %s: %v", strings.Join(target, " "), err)
			}
			plans = append(plans, p)
		}
		return plans
	}

	list := exec.Command(realGo, "test", "-race", "-tags", "integration", "-list", ".", "./...")
	list.Dir = root
	var stderr bytes.Buffer
	list.Stderr = &stderr
	out, err := list.Output()
	if err != nil {
		t.Fatalf("go test -list ./...: %v\n%s", err, stderr.Bytes())
	}
	tests := Listed(out)
	total := 0
	for _, names := range tests {
		total += len(names)
	}
	if len(tests) < 2 || total == 0 {
		t.Fatalf("go test -list ./... listed %d tests in %d packages:\n%s", total, len(tests), out)
	}
	t.Logf("%d tests in %d packages", total, len(tests))
	resolve := func(pkgs []string) ([]string, error) {
		cmd := exec.Command(realGo, append([]string{"list", "-tags", "integration"}, pkgs...)...)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("go list %s: %v", strings.Join(pkgs, " "), err)
		}
		return strings.Fields(string(out)), nil
	}

	parts := record("gate-rest")
	for g := 1; g <= groups; g++ {
		parts = append(parts, record("gate-group", "G="+strconv.Itoa(g))...)
	}
	for name, plans := range map[string][]Plan{"CI's parts": parts, "make gate": record("gate")} {
		problems, err := Count(tests, plans, resolve)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, p := range problems {
			t.Errorf("%s: %s", name, p)
		}
	}
}
