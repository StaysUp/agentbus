package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/staysup/agentbus/jobs"
)

// agentbus up takes -name for its built-in runner; server runs no runner and
// takes none. up and join send the name to control (an enroll, a sign-in),
// so a name jobs.RunnerNameOK refuses exits 2 as they start, before anything
// is made. A runner's own -name is sent only by up's built-in runner, so it
// is not checked: a runner's command from before keeps starting (found in
// review on #813).
func TestNameFlag(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	long := strings.Repeat("n", jobs.MaxRunnerName)
	const rule = "-name must be 1 to 128 bytes of non-blank UTF-8 with no control or direction characters"
	for _, c := range []struct {
		name string
		args []string
		want string // the config's runner name; "" with ok false
		ok   bool
	}{
		{"up with a name", []string{"up", "-name", "Lakshay's Mac"}, "Lakshay's Mac", true},
		{"up with a name in any script", []string{"up", "-name", "Mac ✓ 日本"}, "Mac ✓ 日本", true},
		{"up with the longest name", []string{"up", "-name", long}, long, true},
		{"up with no name", []string{"up"}, "", true},
		{"up with -name empty", []string{"up", "-name", ""}, "", true},
		{"up with a C1 control character", []string{"up", "-name", "a\u0085b"}, "", false},
		{"up with a bidi override", []string{"up", "-name", "a\u202eb"}, "", false},
		{"up with only spaces", []string{"up", "-name", "   "}, "", false},
		{"up with a name one byte too long", []string{"up", "-name", long + "n"}, "", false},
		{"up with a newline", []string{"up", "-name", "my\nmac"}, "", false},
		{"up with a tab", []string{"up", "-name", "my\tmac"}, "", false},
		{"up with DEL", []string{"up", "-name", "my\x7fmac"}, "", false},
		{"up with a name not in UTF-8", []string{"up", "-name", strings.Repeat("\xff", 43)}, "", false},
		// A name is one argument, whatever it looks like (builtinArgs).
		{"up with a name like a flag", []string{"up", "-name", "-server"}, "-server", true},
		{"up with a name like a retired flag", []string{"up", "-name", "-enroll-token-file"}, "-enroll-token-file", true},
		{"up with a name like a retired flag, with =", []string{"up", "-name=--enroll-token-file=x"}, "--enroll-token-file=x", true},
		{"runner with a name", []string{"runner", "-server", "http://127.0.0.1:1", "-name", "box"}, "box", true},
		{"runner with a name like a flag", []string{"runner", "-server", "http://127.0.0.1:1", "-name", "-folder"}, "-folder", true},
		// Not checked: a runner never sends it (up's runner gets up's,
		// checked by up).
		{"runner with a newline", []string{"runner", "-server", "http://127.0.0.1:1", "-name", "a\nb"}, "a\nb", true},
		{"runner with a name too long", []string{"runner", "-server", "http://127.0.0.1:1", "-name", long + "n"}, long + "n", true},
	} {
		var b bytes.Buffer
		cfg, ok := parse(c.args, home, &b)
		if ok != c.ok {
			t.Errorf("%s: ok %v (%q), want %v", c.name, ok, b.String(), c.ok)
			continue
		}
		if !ok {
			if b.String() != "agentbus up: "+rule+"\n" {
				t.Errorf("%s: said %q", c.name, b.String())
			}
			continue
		}
		if cfg.runnerName != c.want {
			t.Errorf("%s: runner name %q, want %q", c.name, cfg.runnerName, c.want)
		}
		// up's built-in runner starts with that name: its command line
		// (builtinArgs), read as the runner reads its own (found in review
		// on #813: -name -enroll-token-file, as two arguments, stopped it).
		if c.args[0] != "up" {
			continue
		}
		var rb bytes.Buffer
		cfg.home = t.TempDir() // up's data folder, which the runner hides
		rc := cfg.builtinConfig(t.TempDir(), "http://127.0.0.1:1", "", "")
		got, ok := parse(builtinArgs(rc), home, &rb)
		if !ok || got.runnerName != c.want || got.mode != modeRunner {
			t.Errorf("%s: the built-in runner's command line %q: ok %v, name %q (%q), want %q",
				c.name, builtinArgs(rc), ok, got.runnerName, rb.String(), c.want)
		}
	}

	// agentbus join checks the name its sign-in sends, says so as join, and
	// makes nothing first. A name it takes goes on to ask control, which
	// here is not there: exit 1, could not be reached.
	for _, c := range []struct {
		name, arg string
		refused   bool
	}{
		{"a newline", "a\nb", true},
		{"a tab", "a\tb", true},
		{"DEL", "a\x7fb", true},
		{"a name one byte too long", long + "n", true},
		{"a name not in UTF-8", strings.Repeat("\xff", 43), true},
		{"a C1 control character", "a\u0085b", true},
		{"a bidi override", "a\u202eb", true},
		{"only spaces", "   ", true},
		{"a name control takes", "Lakshay's Mac ✓", false},
	} {
		root := t.TempDir()
		env := func(k string) string {
			switch k {
			case runnerHomeEnv:
				return root
			case joinCodeEnv:
				return "abe_x"
			}
			return ""
		}
		var j bytes.Buffer
		code := run([]string{"join", "http://127.0.0.1:1", "-name", c.arg}, env, &j, &j)
		said := strings.Contains(j.String(), rule)
		switch {
		case c.refused && (code != 2 || j.String() != "agentbus join: "+rule+"\n"):
			t.Errorf("join with %s: exit %d, %q, want 2 and agentbus join: %s", c.name, code, j.String(), rule)
		case !c.refused && (code != 1 || said || !strings.Contains(j.String(), "could not be reached")):
			t.Errorf("join with %s: exit %d, %q, want it to ask control", c.name, code, j.String())
		}
		if entries, _ := os.ReadDir(root); c.refused && len(entries) != 0 {
			t.Errorf("join with %s made %d entries in the runner's folder before refusing", c.name, len(entries))
		}
	}

	var b bytes.Buffer
	if _, ok := parse([]string{"server", "-name", "x"}, home, &b); ok || !strings.Contains(b.String(), "not defined: -name") {
		t.Errorf("server took -name: %v %q", ok, b.String())
	}
	// up's built-in runner gets up's name (builtinConfig keeps it, and
	// builtinArgs hands it on as -name=).
	cfg, _ := parse([]string{"up", "-name", "Lakshay's Mac"}, home, &b)
	if rc := cfg.builtinConfig(t.TempDir(), "http://127.0.0.1:1", "", ""); rc.runnerName != "Lakshay's Mac" {
		t.Errorf("the built-in runner's name is %q", rc.runnerName)
	}
}
