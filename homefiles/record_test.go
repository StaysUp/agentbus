package homefiles

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A start that fails part way (a granted file that cannot be read just now,
// or the session's .claude.json that cannot be merged into) keeps every file
// of the runner's in the record, the ones after the failure too. Once the
// grants are taken away, every file they put in the session's home goes:
// none stays for good because one turn's start failed.
func TestFailedStartForgetsNoGrant(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file of mode 0000")
	}
	for name, block := range map[string]func(t *testing.T, user, home string) (undo func()){
		"a grant cannot be read": func(t *testing.T, user, _ string) func() {
			one := filepath.Join(user, "one")
			later := time.Now().Add(time.Minute)
			if err := os.Chtimes(one, later, later); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(one, 0); err != nil {
				t.Fatal(err)
			}
			return func() { _ = os.Chmod(one, 0o600) }
		},
		"the session's .claude.json cannot be merged into": func(t *testing.T, _, home string) func() {
			cj := filepath.Join(home, ".claude.json")
			if err := os.Chmod(cj, 0); err != nil {
				t.Fatal(err)
			}
			return func() { _ = os.Chmod(cj, 0o600) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			user, dir := t.TempDir(), t.TempDir()
			home, record := filepath.Join(dir, "S"), filepath.Join(dir, "S.grants")
			if err := os.Mkdir(home, 0o700); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(user, ".claude.json"), `{"mcpServers":{"fs":{"command":"npx"}}}`)
			write(t, filepath.Join(user, "one"), "1")
			write(t, filepath.Join(user, "two"), "2")
			grants := []string{"~/.claude.json", "~/one", "~/two"}
			// A turn's start: every grant copied.
			if err := CopyGrants(home, record, user, grants, signIns); err != nil {
				t.Fatal(err)
			}
			// The next start fails, as it should.
			undo := block(t, user, home)
			if err := CopyGrants(home, record, user, grants, signIns); err == nil {
				t.Fatal("the start did not fail")
			}
			undo()
			// The next one succeeds; then the person takes every grant away.
			if err := CopyGrants(home, record, user, grants, signIns); err != nil {
				t.Fatal(err)
			}
			if err := CopyGrants(home, record, user, nil, signIns); err != nil {
				t.Fatal(err)
			}
			for _, rel := range []string{"one", "two"} {
				if _, err := os.Lstat(filepath.Join(home, rel)); err == nil {
					t.Errorf("~/%s is still in the session's home after its grant was taken away", rel)
				}
			}
		})
	}
}
