//go:build integration

package releasecheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// launchCheckFuncs is the text of the named shell functions of
// launch-check.sh, to run them alone with stubs around them.
func launchCheckFuncs(t *testing.T, names ...string) string {
	t.Helper()
	b, err := os.ReadFile(script(t, "launch-check.sh"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	var out strings.Builder
	for _, n := range names {
		start := strings.Index(s, "\n"+n+"() {")
		if start < 0 {
			t.Fatalf("launch-check.sh has no function %s", n)
		}
		rest := s[start+1:]
		line, _, _ := strings.Cut(rest, "\n")
		end := len(line)
		if !strings.HasSuffix(line, "}") {
			end = strings.Index(rest, "\n}\n")
			if end < 0 {
				t.Fatalf("launch-check.sh's function %s has no end", n)
			}
			end += len("\n}")
		}
		out.WriteString(rest[:end] + "\n")
	}
	return out.String()
}

// runSh runs body with sh in dir, with PATH as given, and answers its
// output and exit status.
func runSh(t *testing.T, dir, path, body string) (string, bool) {
	t.Helper()
	cmd := exec.Command("sh", "-c", body)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + path, "HOME=" + dir}
	out, err := cmd.CombinedOutput()
	return string(out), err == nil
}

// joinOutput is what agentbus join prints, in the shape of
// cmd/agentbus/login.go, with the code BCDF-GHJK.
const joinOutput = `Note: http://host.lima.internal:8961 is plain http: the runner's token crosses the network unencrypted. Use it only on a network you trust.

To let this machine (launch-check-vm) work for http://host.lima.internal:8961, open its cockpit's Machines page and approve it with this code:

    BCDF-GHJK

Waiting for approval, up to 15m0s. Ctrl-C stops waiting.
Approved: this machine is runner run_0123456789abcdef of http://host.lima.internal:8961. Its credential is in /tmp/x/data/runner.json (mode 0600).
Start the runner with: AGENTBUS_HOME=/tmp/x/data /tmp/x/bin/agentbus runner -server http://host.lima.internal:8961 -name launch-check-vm -folder /tmp/x/folder
`

// The remote runner step reads join's code and its runner command from
// join's output, and masks the code in any log it quotes.
func TestLaunchCheckJoinOutput(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "join.log"), joinOutput)
	fn := launchCheckFuncs(t, "join_code", "hide_codes", "runner_command")
	out, ok := runSh(t, dir, os.Getenv("PATH"), fn+`
printf 'code=%s\n' "$(join_code < join.log)"
printf 'cmd=%s\n' "$(runner_command < join.log)"
hide_codes < join.log`)
	if !ok {
		t.Fatalf("the functions failed:\n%s", out)
	}
	if !strings.Contains(out, "code=BCDF-GHJK\n") {
		t.Errorf("join_code did not read the code:\n%s", out)
	}
	if !strings.Contains(out, "cmd=AGENTBUS_HOME=/tmp/x/data /tmp/x/bin/agentbus runner -server http://host.lima.internal:8961 -name launch-check-vm -folder /tmp/x/folder\n") {
		t.Errorf("runner_command did not read the command:\n%s", out)
	}
	masked := out[strings.Index(out, "Note:"):]
	if strings.Contains(masked, "BCDF-GHJK") || !strings.Contains(masked, "****-****") {
		t.Errorf("hide_codes left the code:\n%s", masked)
	}
	if out, _ := runSh(t, dir, os.Getenv("PATH"), fn+`printf 'code=%s\n' "$(echo 'Waiting for approval' | join_code)"`); out != "code=\n" {
		t.Errorf("join_code read a code from output with none: %q", out)
	}
}

// The VM is shared: the check starts it only when it is stopped, and stops
// only a VM it started.
func TestLaunchCheckVMStopsOnlyWhatItStarted(t *testing.T) {
	fn := launchCheckFuncs(t, "vm_up", "vm_down")
	for _, c := range []struct {
		status, calls string
		up            bool
	}{
		{"Running", "list\n", true},
		{"Stopped", "list\nstart\nstop\n", true},
		{"", "list\n", false},
	} {
		t.Run("status "+c.status, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "bin")
			write(t, filepath.Join(bin, "limactl"), `#!/bin/sh
echo "$1" >> "$CALLS"
case "$1" in
  list) printf '%s\n' "$STATUS" ;;
esac
`)
			if err := os.Chmod(filepath.Join(bin, "limactl"), 0o755); err != nil {
				t.Fatal(err)
			}
			calls := filepath.Join(dir, "calls")
			out, ok := runSh(t, dir, bin+":"+os.Getenv("PATH"), "CALLS="+calls+" STATUS='"+c.status+"'; export CALLS STATUS\n"+
				"rvm=agentbus-dev tmp=. vm_started= why=\n"+fn+`
if vm_up; then echo up; else echo "not up: $why"; fi
vm_down || echo "down failed: $why"`)
			if !ok || strings.Contains(out, "down failed") {
				t.Fatalf("vm_up and vm_down failed:\n%s", out)
			}
			if got := strings.HasPrefix(out, "up\n"); got != c.up {
				t.Errorf("vm_up = %v, want %v:\n%s", got, c.up, out)
			}
			b, _ := os.ReadFile(calls)
			if string(b) != c.calls {
				t.Errorf("limactl calls %q, want %q", b, c.calls)
			}
		})
	}
}

// vm-action reads the folder.list machine action until it is done, and
// fails on a refusal or a listing without the folder.
func TestLaunchCheckVMAction(t *testing.T) {
	fn := launchCheckFuncs(t, "field", "step_vm_action")
	for _, c := range []struct {
		name, answers string
		ok            bool
		why           string
	}{
		{"done", `{"id": "job_0123456789abcdef", "state": "done", "result": {"folders": ["data", "folder"]}}`, true, ""},
		{"refused", `{"id": "job_0123456789abcdef", "state": "refused", "refused": "the folder is not there"}`, false, "the folder is not there"},
		{"done without the folder", `{"id": "job_0123456789abcdef", "state": "done", "result": {"folders": ["data"]}}`, false, "does not list folder"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, filepath.Join(dir, "answers"), `{"id": "job_0123456789abcdef", "kind": "folder.list", "state": "queued"}
{"id": "job_0123456789abcdef", "state": "queued"}
`+c.answers+"\n")
			// api answers the lines of answers in turn, the first with 202,
			// and logs the calls; sleep does not wait.
			out, ok := runSh(t, dir, os.Getenv("PATH"), `vm_machine=con_0123456789abcdef vmdir=/tmp/agentbus-launch-vm.abcdef why=
calln=0
api() {
  calln=$((calln + 1))
  echo "$1 $2${3:+ $3}" >> calls
  resp=$(sed -n "${calln}p" answers)
  code=200
  [ "$calln" != 1 ] || code=202
}
sleep() { :; }
`+fn+`
if step_vm_action; then echo PASS; else echo "FAIL $why"; fi`)
			if !ok {
				t.Fatalf("the step's shell failed:\n%s", out)
			}
			if got := strings.HasPrefix(out, "PASS"); got != c.ok || !strings.Contains(out, c.why) {
				t.Errorf("step_vm_action = %q, want pass %v naming %q", out, c.ok, c.why)
			}
			b, _ := os.ReadFile(filepath.Join(dir, "calls"))
			want := `POST /api/v0/machine-actions {"kind":"folder.list","machine":"con_0123456789abcdef","input":{"path":"/tmp/agentbus-launch-vm.abcdef"}}
GET /api/v0/machine-actions/job_0123456789abcdef
GET /api/v0/machine-actions/job_0123456789abcdef
`
			if string(b) != want {
				t.Errorf("calls:\n%s\nwant:\n%s", b, want)
			}
		})
	}
}

// --remote-runner cannot run inside --vm, needs limactl before anything is
// installed, and --help names it.
func TestLaunchCheckRemoteRunnerFlag(t *testing.T) {
	dir := t.TempDir()
	sh := script(t, "launch-check.sh")
	out, _ := runSh(t, dir, os.Getenv("PATH"), `sh "`+sh+`" --help`)
	if !strings.Contains(out, "--remote-runner") || !strings.Contains(out, "vm-turn") {
		t.Errorf("--help does not name --remote-runner and its steps:\n%s", out)
	}
	cmd := exec.Command("sh", sh, "--vm", "--remote-runner")
	cmd.Dir = dir
	b, err := cmd.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 2 || !strings.Contains(string(b), "cannot run inside --vm") {
		t.Errorf("--vm --remote-runner: %v\n%s", err, b)
	}
	// A PATH with the shell's tools and no limactl.
	bin := filepath.Join(dir, "bin")
	for _, tool := range []string{"sh", "sed", "mktemp"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("%s is not installed", tool)
		}
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	cmd = exec.Command(filepath.Join(bin, "sh"), sh, "--remote-runner")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + bin, "HOME=" + dir, "TMPDIR=" + dir}
	b, err = cmd.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 || string(b) != "FAIL vm-install: limactl is not installed\n" {
		t.Errorf("--remote-runner without limactl: %v\n%s", err, b)
	}
}

// vm-stop stops the VM's runner by its pid and any other process that names
// the scratch folder, reports the second, and only then removes the folder.
// A fake limactl runs the VM's commands on this machine. The leftover
// process is checked only where ps runs (a sandbox may refuse it).
func TestLaunchCheckVMStop(t *testing.T) {
	psWorks := exec.Command("ps", "-eo", "pid=,args=").Run() == nil
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	write(t, filepath.Join(bin, "limactl"), `#!/bin/sh
case "$1" in
  shell) shift 4; exec "$@" ;;
  *) echo "limactl $1 was not expected" >&2; exit 1 ;;
esac
`)
	if err := os.Chmod(filepath.Join(bin, "limactl"), 0o755); err != nil {
		t.Fatal(err)
	}
	vmdir := filepath.Join(dir, "agentbus-launch-vm.abcdef")
	write(t, filepath.Join(vmdir, "runner.log"), "runner log\n")
	write(t, filepath.Join(vmdir, "join.log"), joinOutput)
	path := bin + ":" + os.Getenv("PATH")
	// Started by a shell that exits, so neither is this test's child: once
	// stopped, nothing keeps it as a zombie that kill -0 still finds.
	start := func(script string, args ...string) string {
		cmd := exec.Command("sh", append([]string{"-c", script, "sh"}, args...)...)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	runner := start(`sleep 300 > /dev/null 2>&1 & echo $!`)
	write(t, filepath.Join(vmdir, "runner.pid"), runner+"\n")
	var left string
	if psWorks {
		// One process, with the folder in its arguments.
		left = start(`tail -f "$1/runner.log" > /dev/null 2>&1 & echo $!`, vmdir)
	}
	t.Cleanup(func() {
		for _, p := range []string{runner, left} {
			if p != "" {
				_ = exec.Command("kill", "-KILL", p).Run()
			}
		}
	})
	fn := launchCheckFuncs(t, "in_vm", "hide_codes", "vm_down", "vm_stop")
	// The folder is read from a file, never written in the script: the
	// script is this shell's argument, and vm_stop stops every process
	// whose arguments name the folder.
	write(t, filepath.Join(dir, "vmdir"), vmdir)
	out, ok := runSh(t, dir, path, "rvm=agentbus-dev tmp=. vm_started= why= vmdir=$(cat vmdir)\n"+fn+`
if vm_stop; then echo PASS; else echo "FAIL $why"; fi`)
	if !ok {
		t.Fatalf("vm_stop's shell failed:\n%s", out)
	}
	if psWorks {
		if !strings.HasPrefix(out, "FAIL still running in agentbus-dev, now stopped: "+left) {
			t.Errorf("vm_stop = %q, want it to report %s still running", out, left)
		}
	} else if out != "PASS\n" {
		t.Errorf("vm_stop = %q, want PASS", out)
	}
	for _, p := range []string{runner, left} {
		if p != "" && exec.Command("kill", "-0", p).Run() == nil {
			t.Errorf("process %s still runs after vm_stop", p)
		}
	}
	if _, err := os.Stat(vmdir); !os.IsNotExist(err) {
		t.Errorf("the scratch folder is still there: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "vm-join.log"))
	if err != nil || strings.Contains(string(b), "BCDF-GHJK") || !strings.Contains(string(b), "****-****") {
		t.Errorf("the kept join log is missing or shows the code: %v\n%s", err, b)
	}
}
