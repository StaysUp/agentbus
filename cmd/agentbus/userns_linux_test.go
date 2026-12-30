package main

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Only up and runner start themselves again in a namespace; AGENTBUS_USERNS
// =off keeps them out.
func TestUsernsOnlyWhereItShould(t *testing.T) {
	t.Parallel()
	env := func(k string) string {
		if k == usernsEnv {
			return usernsOff
		}
		return ""
	}
	for _, args := range [][]string{nil, {"server"}, {"version"}, {"api", "GET", "/api/v0/turns"}, {"up"}, {"runner", "-server", "http://x"}} {
		if code, done := userns(args, env, io.Discard); done || code != 0 {
			t.Fatalf("%v: done %v, code %d", args, done, code)
		}
	}
}

// The probe for an overlay writes nothing where old copies are, and leaves
// nothing in the work folder, whatever it answers. With no copies folder there,
// it makes none.
func TestTheOverlayProbeLeavesNoTrace(t *testing.T) {
	t.Parallel()
	work := filepath.Join(t.TempDir(), "work")
	names := func() string {
		t.Helper()
		var all []string
		err := filepath.WalkDir(work, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			fi, err := d.Info()
			if err == nil && p != work {
				all = append(all, p+" "+fi.ModTime().String())
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(all, "\n")
	}
	overlayIn(work)
	if left := names(); left != "" {
		t.Errorf("a probe in a new work folder left:\n%s", left)
	}
	if err := os.MkdirAll(filepath.Join(copiesIn(work), ".isolation", "ws_0123456789abcdef"), 0o700); err != nil {
		t.Fatal(err)
	}
	was := names()
	overlayIn(work)
	if now := names(); now != was {
		t.Errorf("a probe changed the work folder:\n%s\nwas:\n%s", now, was)
	}
}

// Issue #146: with no namespace, up says why in one line, that turns run all the
// same, and nothing to install.
func TestOutsideLine(t *testing.T) {
	t.Parallel()
	why := "the namespace was made but cannot mount (make-rslave: permission denied)"
	if got, want := outsideLine(why), "running outside a user namespace, which no turn needs: "+why; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
}
