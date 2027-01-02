package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// install.sh writes the AppArmor profile a release up to 0.7.8 needs, with
// the rules of the packaging/apparmor/agentbus those releases carried: user
// namespaces for the binary at its path, and nothing else.
func TestAppArmorProfileInInstall(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join(root(t), "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "abi <abi/4.0>,")
	j := strings.Index(s[max(i, 0):], "\n}\n")
	if i < 0 || j < 0 {
		t.Fatal("install.sh holds no profile")
	}
	const want = "abi <abi/4.0>,\ninclude <tunables/global>\n\n" +
		"profile agentbus \"$1\" flags=(unconfined) {\n  userns,\n\n  include if exists <local/agentbus>\n}\n"
	if got := s[i : i+j+3]; got != want {
		t.Fatalf("install.sh's profile:\n%s\nwant 0.7.8's:\n%s", got, want)
	}
}

// profilePathChars are the characters a path an AppArmor profile names may
// hold: AppArmor reads a profile's path as a pattern, and these are never
// part of one, so the path names one file.
const profilePathChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._+-"

// install.sh's plain_path takes a path for a profile only when it holds no
// other character than profilePathChars: a path with a space gets none
// (review round 1), and none with a pattern's character.
func TestProfilePathPlain(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join(root(t), "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, "plain_path() {")
	j := strings.Index(s[max(i, 0):], "\n}\n")
	if i < 0 || j < 0 {
		t.Fatal("install.sh has no plain_path")
	}
	fn := s[i : i+j+3]
	if !strings.Contains(fn, "*[!"+profilePathChars+"]*") {
		t.Fatalf("install.sh's plain_path does not test profilePathChars:\n%s", fn)
	}
	for _, p := range []string{
		"/usr/local/bin/agentbus", "/opt/agentbus-ci/netjail.test", "/opt/a+b/agent_bus-1.0",
		"/opt/Agent Bus/agentbus", "/opt/it's/agentbus", `/opt/"x"/agentbus`, "/opt/*/agentbus",
		"/opt/{a,b}/agentbus", "/opt/a?b", "/opt/[ab]", "/opt/a^b", "/opt/@{HOME}", "/opt/$x", "/opt/#x",
		`/opt/a\b`, "/opt/tab\there", "/opt/ünï", "",
	} {
		err := exec.Command("sh", "-c", fn+`plain_path "$1"`, "sh", p).Run()
		sh := err == nil
		if _, ok := err.(*exec.ExitError); err != nil && !ok {
			t.Fatal(err)
		}
		if goes := p != "" && strings.Trim(p, profilePathChars) == ""; sh != goes {
			t.Errorf("%q: install.sh says %v, want %v", p, sh, goes)
		}
	}
}
