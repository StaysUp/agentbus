package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// #145: the install's last lines name the exact next command, up -open,
// which opens the cockpit signed in; never a bare up, which only prints the
// one-use link. #165: by the path of the binary just installed, never a bare
// agentbus, which may be another one earlier on PATH, or none.
func TestInstallSaysUpOpenNext(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join(root(t), "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	sh := string(b)
	if want := `say "Next: '$quoted_bin' up -open"`; !strings.Contains(sh, want) {
		t.Errorf("install.sh does not end with %s", want)
	}
	if strings.Contains(sh, `up"`+"\n") {
		t.Error("install.sh still says a bare up as the next step")
	}
	if strings.Contains(sh, `"Next: agentbus `) {
		t.Error("install.sh still says a bare agentbus as the next step")
	}
}

// #1001: on Linux with no display there is no browser to open, so the last
// lines name both choices, one line each: up for control and agents here,
// server for control alone. On a Linux desktop and on macOS they say up -open,
// as before.
func TestInstallNamesServerWithNoDisplay(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join(root(t), "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	fn := shFunc(t, string(b), "next_steps")
	run := func(os, display, wayland string) string {
		t.Helper()
		cmd := exec.Command("sh", "-euc", `say() { printf '%s\n' "$*"; }
os=`+os+` quoted_bin=/h/bin/agentbus
`+fn+"next_steps")
		cmd.Env = append(ownEnv(t).Environ(), "DISPLAY="+display, "WAYLAND_DISPLAY="+wayland)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %q %q: %v: %s", os, display, wayland, err, out)
		}
		return string(out)
	}
	const open = "Next: '/h/bin/agentbus' up -open\n"
	headless := run("linux", "", "")
	lines := strings.Split(strings.TrimSuffix(headless, "\n"), "\n")
	if len(lines) < 2 || !strings.HasPrefix(lines[0], "Next: '/h/bin/agentbus' up ") || !strings.Contains(lines[0], "agents on this machine") ||
		!strings.HasPrefix(lines[1], "  or: '/h/bin/agentbus' server ") || !strings.Contains(lines[1], "control alone") || strings.Contains(headless, "-open") {
		t.Errorf("Linux with no display: %q", headless)
	}
	for _, c := range [][3]string{{"linux", ":0", ""}, {"linux", "", "wayland-0"}, {"darwin", "", ""}} {
		if got := run(c[0], c[1], c[2]); !strings.HasPrefix(got, open) || strings.Contains(got, " server ") {
			t.Errorf("%s DISPLAY=%q WAYLAND_DISPLAY=%q: %q", c[0], c[1], c[2], got)
		}
	}
}

// The one install.sh serves every version a person asks for: a release up to
// 0.7.8 may build the box, so it still gets the AppArmor profile, or the command
// for it. A later one hears nothing of it.
func TestInstallSetsUpTheBoxOfAnOlderRelease(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join(root(t), "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	fn := shFunc(t, string(b), "old_release") + shFunc(t, string(b), "old_box")
	run := func(version, uid, answer, needs string) string {
		cmd := exec.Command("sh", "-euc", `say() { printf '%s\n' "$*"; }
needs_apparmor() { `+needs+`; }
id() { echo `+uid+`; }
install_apparmor() { say "profile for $1"; exit 1; }
repo=r version=`+version+`
`+fn+"old_box /b/agentbus; echo went on")
		cmd.Env = append(ownEnv(t).Environ(), "AGENTBUS_APPARMOR="+answer)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", version, err, out)
		}
		return string(out)
	}
	const quiet = "went on\n"
	for _, v := range []string{"0.6.11", "0.7.0", "0.7.8", "0.7.8-check.1"} {
		if got := run(v, "0", "yes", "true"); got != "profile for /b/agentbus\n"+quiet {
			t.Errorf("%s as root, yes: %q", v, got)
		}
		for _, uid := range []string{"0", "501"} {
			if got := run(v, uid, "", "true"); !strings.Contains(got, "sudo AGENTBUS_VERSION="+v+" AGENTBUS_APPARMOR=yes sh") {
				t.Errorf("%s as %s: no command: %q", v, uid, got)
			}
		}
		if got := run(v, "0", "yes", "false"); got != quiet {
			t.Errorf("%s where no profile is needed: %q", v, got)
		}
	}
	for _, v := range []string{"0.7.9", "0.7.10", "0.7.80", "0.8.0", "0.10.1", "1.0.0"} {
		if got := run(v, "0", "yes", "true"); got != quiet {
			t.Errorf("%s: %q", v, got)
		}
	}
}

// shFunc is install.sh's function name, from its line "name() {" to its
// closing "}" line, with both.
func shFunc(t *testing.T, sh, name string) string {
	t.Helper()
	_, fn, ok := strings.Cut(sh, "\n"+name+"() {")
	fn, _, ok2 := strings.Cut(fn, "\n}\n")
	if !ok || !ok2 {
		t.Fatalf("install.sh has no %s", name)
	}
	return name + "() {" + fn + "\n}\n"
}
