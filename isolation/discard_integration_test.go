//go:build integration

package isolation

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

// Exit without defers at each filesystem publication boundary, just as a
// runner killed there would. Load must recover before exposing the copy.
func TestDiscardPublicationRestart(t *testing.T) {
	if step := os.Getenv("AGENTBUS_TEST_DISCARD_STEP"); step != "" {
		s, err := LoadID(os.Getenv("AGENTBUS_TEST_DISCARD_WORKDIR"), "job_1")
		if err != nil {
			t.Fatal(err)
		}
		discardStep = func(at string) {
			if at == step {
				os.Exit(86)
			}
		}
		if err := (copyBackend{}).RestoreTo(s, "t1"); err != nil {
			t.Fatal(err)
		}
		t.Fatal("publication never reached the requested boundary")
	}
	for _, step := range []string{"pending", "saved-state", "saved-copy", "placed-copy", "placed-state", "recovery-refused", "recovery-marker-missing", "committed"} {
		t.Run(step, func(t *testing.T) {
			src := t.TempDir()
			fixture(t, src, map[string]string{"a.txt": "base\n", ".gitignore": "ignored/\n"})
			b, s := open(t, Copy, src)
			if s.ID != "job_1" {
				t.Fatalf("fixture space id: %q", s.ID)
			}
			fixture(t, s.Dir, map[string]string{"a.txt": "applied\n"})
			if _, err := b.Checkpoint(s, "t1"); err != nil {
				t.Fatal(err)
			}
			fixture(t, s.Dir, map[string]string{"a.txt": "later\n"})
			if _, err := b.Checkpoint(s, "t2"); err != nil {
				t.Fatal(err)
			}
			fixture(t, s.Dir, map[string]string{"b.txt": "unrecorded\n\x00original bytes\n", "ignored/keep": "keep\n"})
			beforeCopy, beforeState := stateUnder(t, s.Root), stateUnder(t, s.state())
			boundary := step
			blocked := step == "recovery-refused" || step == "recovery-marker-missing"
			if blocked {
				boundary = "placed-state"
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestDiscardPublicationRestart$")
			cmd.Env = append(os.Environ(), "AGENTBUS_TEST_DISCARD_STEP="+boundary, "AGENTBUS_TEST_DISCARD_WORKDIR="+s.Workdir)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 86 {
				t.Fatalf("interruption at %s: %v\n%s", step, err, out)
			}
			if blocked {
				// An unreadable recovery record must block both Load and a
				// new Open; neither may replace the copy with a fresh one.
				marker := filepath.Join(s.discardDir(), "pending")
				var err error
				if step == "recovery-marker-missing" {
					err = os.Remove(marker)
				} else {
					err = os.WriteFile(marker, []byte("not a recovery record"), 0o600)
				}
				if err != nil {
					t.Fatal(err)
				}
				if _, err := LoadID(s.Workdir, s.ID); !errors.Is(err, ErrDiscardRecovery) {
					t.Fatalf("load with obstructed recovery: %v", err)
				}
				if _, err := b.Open(Request{ID: s.ID, Workdir: s.Workdir, Folder: src, Ref: s.Ref}); !errors.Is(err, ErrDiscardRecovery) {
					t.Fatalf("open with obstructed recovery: %v", err)
				}
				if err := RemoveLeft(s.Workdir, s.ID); !errors.Is(err, ErrDiscardRecovery) {
					t.Fatalf("cleanup with obstructed recovery: %v", err)
				}
				sameTree(t, "saved original files", filepath.Join(s.discardDir(), "old-copy"), beforeCopy)
				sameTree(t, "saved original metadata", filepath.Join(s.discardDir(), "old-state"), beforeState)
				if err := os.WriteFile(marker, []byte("discard\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			again, err := LoadID(s.Workdir, s.ID)
			if err != nil {
				t.Fatal(err)
			}
			again.Lender = s.Lender
			if step != "committed" {
				sameTree(t, "recovered working files", again.Root, beforeCopy)
				sameTree(t, "recovered checkpoint metadata", again.state(), beforeState)
				if got := read(t, filepath.Join(again.Dir, "b.txt")); got != "unrecorded\n\x00original bytes\n" {
					t.Fatalf("recovered b.txt = %q", got)
				}
				if err := b.RestoreTo(again, "t1"); err != nil {
					t.Fatalf("retry Discard: %v", err)
				}
			}
			if got := read(t, filepath.Join(again.Dir, "b.txt")); got != "<missing>" {
				t.Fatalf("completed Discard b.txt = %q", got)
			}
			if got := read(t, filepath.Join(again.Dir, "a.txt")); got != "applied\n" {
				t.Fatalf("completed Discard a.txt = %q", got)
			}
			if got := read(t, filepath.Join(again.Dir, "ignored/keep")); got != "keep\n" {
				t.Fatalf("Discard removed ignored work: %q", got)
			}
			if got := names(t, b, again); !reflect.DeepEqual(got, []string{Base, "t1"}) {
				t.Fatalf("Discard checkpoint metadata: %v", got)
			}
			// A later checkpoint must not find a pruned t2 ref and silently
			// resurrect its old content.
			fixture(t, again.Dir, map[string]string{"a.txt": "after retry\n"})
			if _, err := b.Checkpoint(again, "t2"); err != nil {
				t.Fatal(err)
			}
			if _, err := applyIn(t, again, src, Base, "t2"); err != nil {
				t.Fatal(err)
			}
			if read(t, filepath.Join(src, "b.txt")) != "<missing>" ||
				read(t, filepath.Join(src, "a.txt")) != "after retry\n" {
				t.Fatal("later Apply resurrected discarded content")
			}
			t.Logf("publication=%s restart=recovered retry=discarded later_apply=no_b.txt", step)
		})
	}
}
