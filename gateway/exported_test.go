package gateway_test

// Tests of the guard and the redactor through what they export:
// gateway.DecideCommand and redact.String, the calls a program outside this
// module makes. A test written against them from outside the module can be
// added to this file as it is.

import (
	"testing"

	"github.com/staysup/agentbus/gateway"
)

// sandbox is every command and tool allowed, with two commands forbidden.
var sandbox = gateway.Rules{
	Allow:    []string{"*", "tool:*"},
	Forbid:   []string{"rm", "git push"},
	Unlisted: gateway.Ask,
}

// A forbidden command is refused in every shape the shell runs it in: brace
// expansion, and each wrapper's options, those the guard's tables hold and
// those they do not.
func TestDecideCommandRefusesEveryShape(t *testing.T) {
	for _, line := range []string{
		"rm -rf x", // the plain shape, refused before as well
		// Brace expansion: bash runs rm.
		"{rm,-rf} x",
		"r{m,} x",
		// git with a global option before the subcommand.
		"git --attr-source HEAD push",
		// xargs, GNU and BSD.
		"xargs --max-chars 100 rm x",
		"xargs --process-slot-var V rm x",
		"xargs -J % rm %",
		// env, GNU and BSD.
		"env -a foo rm x",
		"env --argv0 foo rm x",
		"env -P /bin rm x",
		// GNU time.
		"/usr/bin/time --format %e rm x",
		"/usr/bin/time --output /dev/null rm x",
	} {
		if dec, _ := gateway.DecideCommand(sandbox, line); dec != gateway.Refuse {
			t.Errorf("DecideCommand(%q) = %v, want Refuse", line, dec)
		}
	}
}

// Ordinary commands still run without a person: a glob in an argument no rule
// compares, git and go with their arguments, and rm when no entry forbids it.
func TestDecideCommandRunsOrdinaryCommands(t *testing.T) {
	narrow := gateway.Rules{Allow: []string{"ls", "git status", "go test", "rm"}, Unlisted: gateway.Ask}
	open := gateway.Rules{Allow: []string{"*"}, Forbid: []string{"git push"}, Unlisted: gateway.Ask}
	for _, line := range []string{
		"ls *.go",
		"git status",
		"go test ./...",
		"rm -rf build",
	} {
		for name, r := range map[string]gateway.Rules{"narrow": narrow, "open": open} {
			if dec, _ := gateway.DecideCommand(r, line); dec != gateway.Allow {
				t.Errorf("%s: DecideCommand(%q) = %v, want Allow", name, line, dec)
			}
		}
	}
}
