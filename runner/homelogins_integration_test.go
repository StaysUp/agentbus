//go:build integration

package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/queue"
)

const probedAgent = "a_1111111111111111"

// codexHome is a runner with one agent's codex home, whose codex is script, and the
// path of the login file in that home.
func codexHome(t *testing.T, script string) (r *Runner, login string) {
	t.Helper()
	r, root := storageRunner(t)
	tool := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	r.cfg.LookPath = func(name string) (string, error) {
		if name == "codex" {
			return tool, nil
		}
		return "", errors.New("not here")
	}
	r.wantHomes(1, []queue.WantedHome{{Agent: probedAgent, Harness: "codex"}})
	r.makeHomes()
	return r, filepath.Join(root, "work", "homes", "agents", probedAgent, ".codex", "auth.json")
}

// A person who logs in while the tool is asked has a login the answer does not know.
// Control refuses a turn on a login that was there and ended, so the row must not read
// as one: it reads no login, and the next probe reads the new one.
func TestALoginMadeDuringAProbeIsNotOneThatEnded(t *testing.T) {
	r, login := codexHome(t, `test -f "$CODEX_HOME/auth.json" && exit 0
echo '{"tokens":{}}' > "$CODEX_HOME/auth.json"
exit 1
`)
	rows := r.probeHomes(context.Background())
	if !isThere(login) {
		t.Fatal("the stand-in made no login while it was asked")
	}
	if len(rows) != 1 || rows[0].Login != harness.LoginNo || rows[0].Own {
		t.Fatalf("rows %+v, want no login, and none of its own that ended", rows)
	}
	if rows = r.probeHomes(context.Background()); len(rows) != 1 || rows[0].Login != harness.LoginYes || !rows[0].Own {
		t.Fatalf("rows %+v, want the new login", rows)
	}
}

// A login no file showed before the tool was asked, as one in the macOS Keychain or one
// made just then, is the home's own once the tool says yes.
func TestALoginOnlyTheToolSeesIsTheHomesOwn(t *testing.T) {
	r, login := codexHome(t, "exit 0\n")
	rows := r.probeHomes(context.Background())
	if isThere(login) {
		t.Fatal("a login file is there: this tests a login with none")
	}
	if len(rows) != 1 || rows[0].Login != harness.LoginYes || !rows[0].Own {
		t.Fatalf("rows %+v, want a login of its own", rows)
	}
}
