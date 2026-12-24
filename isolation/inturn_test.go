package isolation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/staysup/agentbus/workspace"
)

// inTurnCopy is a shadow copy of a folder with a.txt and keep.txt, whose
// earlier turn made start.txt (checkpoint "start", where the running turn
// started), and whose running turn has since, with no checkpoint, changed
// a.txt's first line, edited keep.txt and made mid.txt. The folder then
// changed a.txt's last line and added theirs.txt.
func inTurnCopy(t *testing.T) (Backend, *Space, string) {
	t.Helper()
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "line1\nline2\nline3\n", "keep.txt": "k\n"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}
	fixture(t, s.Dir, map[string]string{"keep.txt": "k\n", "start.txt": "an earlier turn\n"})
	if _, err := b.Checkpoint(s, "start"); err != nil {
		t.Fatal(err)
	}
	fixture(t, s.Dir, map[string]string{"a.txt": "OURS\nline2\nline3\n", "keep.txt": "k\nmid-turn\n", "mid.txt": "made mid-turn\n"})
	fixture(t, src, map[string]string{"a.txt": "line1\nline2\nTHEIRS\n", "theirs.txt": "yours\n"})
	return b, s, src
}

// stopWrite sets testStopWrite for the test.
func stopWrite(t *testing.T, f func(path string) error) {
	testStopWrite = f
	t.Cleanup(func() { testStopWrite = nil })
}

// records are the copy's update records since checkpoint "start".
func records(t *testing.T, s *Space) []Update {
	t.Helper()
	us, err := UpdatesBetween(s, "start", "")
	if err != nil {
		t.Fatal(err)
	}
	return us
}

func wantFiles(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	for p, w := range want {
		if got := read(t, filepath.Join(dir, p)); got != w {
			t.Errorf("%s = %q, want %q", p, got, w)
		}
	}
}

// A running turn's update commits the copy as it stands first (ours), so
// the turn's edits since its start are kept; the merge brings the folder's
// changes in; the turn's own edits are start..ours, while ours..merge holds
// only the folder's; and the copy's private git keeps what the merge did.
func TestUpdateInTurnKeepsTheTurnsEdits(t *testing.T) {
	b, s, src := inTurnCopy(t)
	res, err := b.UpdateInTurn(s, "", at(src))
	if err != nil || !res.Clean || res.Ours == "" || res.Merged == "" || len(res.Unresolved) != 0 {
		t.Fatalf("update: %+v, %v", res, err)
	}
	wantFiles(t, s.Dir, map[string]string{"a.txt": "OURS\nline2\nTHEIRS\n", "keep.txt": "k\nmid-turn\n",
		"mid.txt": "made mid-turn\n", "theirs.txt": "yours\n"})
	if got := diffNames(t, b, s, "start", res.Ours); !slices.Equal(got, []string{"a.txt", "keep.txt", "mid.txt"}) {
		t.Errorf("the turn's own edits: %v", got)
	}
	if got := diffNames(t, b, s, res.Ours, res.Merged); !slices.Equal(got, []string{"a.txt", "theirs.txt"}) {
		t.Errorf("the merge's own changes: %v", got)
	}
	if got := diffNames(t, b, s, res.Theirs, res.Merged); !slices.Equal(got, []string{"a.txt", "keep.txt", "mid.txt", "start.txt"}) {
		t.Errorf("from the folder as read to the merge (what an apply writes): %v", got)
	}
	us := records(t, s)
	if len(us) != 1 || !us[0].Written || us[0].Ours != res.Ours || us[0].Theirs != res.Theirs || us[0].Merged != res.Merged || us[0].Unresolved != nil {
		t.Fatalf("the record: %+v, want this merge, written", us)
	}
	// The copy holds the merge: a checkpoint now records nothing new.
	if end, err := b.Checkpoint(s, "end"); err != nil || end.Name != res.Merged {
		t.Fatalf("a checkpoint after the update: %+v, %v; want the merge itself", end, err)
	}
}

// A line both changed goes in with git's conflict markers, named, and the
// record keeps the list.
func TestUpdateInTurnLeavesMarkers(t *testing.T) {
	b, s, src := inTurnCopy(t)
	fixture(t, src, map[string]string{"a.txt": "FOLDER\nline2\nline3\n"})
	res, err := b.UpdateInTurn(s, "", at(src))
	if err != nil || !res.Clean || !slices.Equal(res.Unresolved, []string{"a.txt"}) || res.Left != nil {
		t.Fatalf("update: %+v, %v", res, err)
	}
	got := read(t, filepath.Join(s.Dir, "a.txt"))
	if !strings.Contains(got, "<<<<<<<") || !strings.Contains(got, "OURS") || !strings.Contains(got, "FOLDER") {
		t.Fatalf("a.txt = %q, want both sides between markers", got)
	}
	if read(t, filepath.Join(s.Dir, "mid.txt")) != "made mid-turn\n" {
		t.Fatal("the turn's edit was lost")
	}
	if us := records(t, s); len(us) != 1 || !slices.Equal(us[0].Unresolved, []string{"a.txt"}) {
		t.Fatalf("the record: %+v", us)
	}
}

// A process the agent started writes after the update saved the copy and
// before it writes the merge (review t_a0ad5e09395fba35 P1: reset --hard
// replaced those writes, in files the merge did not change too). A file the
// merge does not change keeps the write. A file the merge changes is never
// written over: both changes are joined, with markers where they meet, and
// the file is named.
func TestUpdateInTurnKeepsABackgroundWrite(t *testing.T) {
	b, s, src := inTurnCopy(t)
	fixture(t, src, map[string]string{"b.txt": "b1\nb2\nb3\n"})
	// The folder is read after the save and before the write: the moment
	// the background process writes.
	background := func(string) (string, bool) {
		fixture(t, s.Dir, map[string]string{
			"keep.txt":   "k\nmid-turn\nwritten in the background\n", // the merge does not change it
			"a.txt":      "BACKGROUND\nline2\nline3\n",               // the merge changes its last line
			"theirs.txt": "the background made this name first\n",    // the merge adds it
			"mid.txt":    "made mid-turn, then more\n",               // the turn's own, not in the merge
		})
		return src, true
	}
	res, err := b.UpdateInTurn(s, "", background)
	if err != nil || !res.Clean {
		t.Fatalf("update: %+v, %v", res, err)
	}
	wantFiles(t, s.Dir, map[string]string{
		"keep.txt": "k\nmid-turn\nwritten in the background\n",
		"mid.txt":  "made mid-turn, then more\n",
		"b.txt":    "b1\nb2\nb3\n", // untouched since the save: taken in
		// The background's line and the folder's, joined: neither lost.
		"a.txt": "BACKGROUND\nline2\nTHEIRS\n",
	})
	if got := read(t, filepath.Join(s.Dir, "theirs.txt")); !strings.Contains(got, "the background made this name first") ||
		!strings.Contains(got, "yours") || !strings.Contains(got, "<<<<<<< "+workspace.MergeOurs) {
		t.Errorf("theirs.txt = %q, want what the background wrote against the folder's, between markers", got)
	}
	if want := []string{"a.txt", "theirs.txt"}; !slices.Equal(res.Left, want) || !slices.Equal(res.Unresolved, want) {
		t.Errorf("left %v, unresolved %v; want %v named", res.Left, res.Unresolved, want)
	}
	// The turn's end holds every background write as the turn's own edit.
	end, err := b.Checkpoint(s, "end")
	if err != nil {
		t.Fatal(err)
	}
	if got := diffNames(t, b, s, res.Merged, end.Name); !slices.Equal(got, []string{"a.txt", "keep.txt", "mid.txt", "theirs.txt"}) {
		t.Errorf("after the merge the turn changed %v", got)
	}
}

// An update that fails after it saved the copy, then one more edit, then the
// update again (review t_a0ad5e09395fba35 P1: the retry took the first
// attempt's save for its own, and the merge wrote over the later edit).
// Each attempt saves the copy under its own fresh id.
func TestUpdateInTurnRetrySavesTheLaterEdit(t *testing.T) {
	b, s, src := inTurnCopy(t)
	if _, err := b.UpdateInTurn(s, "", func(string) (string, bool) { return "", false }); !errors.Is(err, ErrNoFolder) {
		t.Fatalf("the first attempt: %v, want ErrNoFolder", err)
	}
	fixture(t, s.Dir, map[string]string{"a.txt": "LATER\nline2\nline3\n", "later.txt": "after the failed attempt\n"})
	res, err := b.UpdateInTurn(s, "", at(src))
	if err != nil || !res.Clean || len(res.Unresolved) != 0 {
		t.Fatalf("the retry: %+v, %v", res, err)
	}
	wantFiles(t, s.Dir, map[string]string{"a.txt": "LATER\nline2\nTHEIRS\n", "later.txt": "after the failed attempt\n", "theirs.txt": "yours\n"})
	if got := diffNames(t, b, s, "start", res.Ours); !slices.Contains(got, "later.txt") {
		t.Errorf("the retry's save holds %v, without the later edit", got)
	}
	// A failure once the merge is made is the same: the next attempt
	// finishes that merge, then saves afresh.
	fixture(t, src, map[string]string{"second.txt": "the folder again\n"})
	stopWrite(t, func(string) error { return errors.New("stopped") })
	if _, err := b.UpdateInTurn(s, res.Theirs, at(src)); err == nil {
		t.Fatal("the stopped write answered no error")
	}
	testStopWrite = nil
	fixture(t, s.Dir, map[string]string{"later.txt": "edited again\n"})
	third, err := b.UpdateInTurn(s, records(t, s)[1].Theirs, at(src))
	if err != nil || !third.Clean {
		t.Fatalf("the third: %+v, %v", third, err)
	}
	wantFiles(t, s.Dir, map[string]string{"later.txt": "edited again\n", "second.txt": "the folder again\n"})
	if us := records(t, s); len(us) != 3 || !us[0].Written || !us[1].Written || !us[2].Written {
		t.Fatalf("records %+v, want the three merges, each written", us)
	}
}

// A write that stopped part way is finished forward from git's objects: a
// path still as the save or the merge has it is written from the merge, and
// one changed since is never written over (design answer 5; review rounds
// R1, R8, R10). The record keeps the merge's own conflict-marker list
// through it, and gains the files left (review t_a0ad5e09395fba35 P1: a
// recovered merge was rebuilt without its list, so an apply could write
// markers into the person's folder).
func TestUpdateInTurnFinishesForward(t *testing.T) {
	b, s, src := inTurnCopy(t)
	fixture(t, src, map[string]string{"a.txt": "FOLDER\nline2\nline3\n", "b.txt": "folder b\n", "c.txt": "folder c\n"})
	// The write stops before c.txt: a.txt and b.txt are written, c.txt and
	// theirs.txt are not.
	stopWrite(t, func(p string) error {
		if p == "c.txt" {
			return errors.New("stopped")
		}
		return nil
	})
	if _, err := b.UpdateInTurn(s, "", at(src)); err == nil {
		t.Fatal("the stopped write answered no error")
	}
	testStopWrite = nil
	us := records(t, s)
	if len(us) != 1 || us[0].Written || !slices.Equal(us[0].Unresolved, []string{"a.txt"}) {
		t.Fatalf("the record of the stopped merge: %+v, want it unwritten, with its marker list", us)
	}
	if _, err := os.Lstat(filepath.Join(s.Dir, "theirs.txt")); !os.IsNotExist(err) {
		t.Fatalf("theirs.txt was written before the stop (%v)", err)
	}
	// The agent goes on meanwhile: it makes theirs.txt itself.
	fixture(t, s.Dir, map[string]string{"theirs.txt": "the agent's own\n"})
	done, err := FinishUpdates(s)
	if err != nil || len(done) != 1 {
		t.Fatalf("finish: %+v, %v", done, err)
	}
	if !done[0].Written || !slices.Equal(done[0].Left, []string{"theirs.txt"}) || !slices.Equal(done[0].Unresolved, []string{"a.txt", "theirs.txt"}) {
		t.Fatalf("the finished record: %+v", done[0])
	}
	if us := records(t, s); len(us) != 1 || !slices.Equal(us[0].Unresolved, []string{"a.txt", "theirs.txt"}) || !us[0].Written {
		t.Fatalf("read back: %+v", us)
	}
	wantFiles(t, s.Dir, map[string]string{"b.txt": "folder b\n", "c.txt": "folder c\n", "mid.txt": "made mid-turn\n"})
	if got := read(t, filepath.Join(s.Dir, "a.txt")); !strings.Contains(got, "<<<<<<<") || !strings.Contains(got, "FOLDER") {
		t.Errorf("a.txt = %q, want the merge's markers", got)
	}
	if got := read(t, filepath.Join(s.Dir, "theirs.txt")); !strings.Contains(got, "<<<<<<< "+workspace.MergeOurs) || !strings.Contains(got, "the agent's own") || !strings.Contains(got, "yours") {
		t.Errorf("theirs.txt = %q, want the agent's against the merge's, between markers", got)
	}
	// Nothing part way: nothing to finish, and nothing marked twice.
	if again, err := FinishUpdates(s); err != nil || again != nil {
		t.Fatalf("a second finish: %v, %v", again, err)
	}
}

// A file changed since the save that markers cannot show is left as it is,
// and named.
func TestUpdateInTurnNeverWritesOverABinaryEdit(t *testing.T) {
	b, s, src := inTurnCopy(t)
	fixture(t, src, map[string]string{"bin.dat": "folder\x00binary\n"})
	stopWrite(t, func(p string) error {
		if p == "" {
			return errors.New("stopped")
		}
		return nil
	})
	if _, err := b.UpdateInTurn(s, "", at(src)); err == nil {
		t.Fatal("the stopped write answered no error")
	}
	testStopWrite = nil
	if err := os.Symlink("elsewhere", filepath.Join(s.Dir, "bin.dat")); err != nil {
		t.Fatal(err)
	}
	done, err := FinishUpdates(s)
	if err != nil || len(done) != 1 || !slices.Equal(done[0].Left, []string{"bin.dat"}) {
		t.Fatalf("finish: %+v, %v", done, err)
	}
	if target, err := os.Readlink(filepath.Join(s.Dir, "bin.dat")); err != nil || target != "elsewhere" {
		t.Fatalf("the edit was written over: %q, %v", target, err)
	}
}

// Two updates in one turn: the second merges from the first's theirs, so
// the folder's first change is not taken in twice, and the records come
// back in order.
func TestUpdateInTurnTwice(t *testing.T) {
	b, s, src := inTurnCopy(t)
	first, err := b.UpdateInTurn(s, "", at(src))
	if err != nil || !first.Clean {
		t.Fatalf("first: %+v, %v", first, err)
	}
	fixture(t, s.Dir, map[string]string{"later.txt": "after the first update\n"})
	fixture(t, src, map[string]string{"second.txt": "the folder again\n"})
	second, err := b.UpdateInTurn(s, first.Theirs, at(src))
	if err != nil || !second.Clean {
		t.Fatalf("second: %+v, %v", second, err)
	}
	if got := diffNames(t, b, s, second.Ours, second.Merged); !slices.Equal(got, []string{"second.txt"}) {
		t.Errorf("the second merge's own changes: %v, want second.txt only", got)
	}
	if got := diffNames(t, b, s, first.Merged, second.Ours); !slices.Equal(got, []string{"later.txt"}) {
		t.Errorf("the turn's edits between the updates: %v", got)
	}
	if us := records(t, s); len(us) != 2 || us[0].Merged != first.Merged || us[1].Merged != second.Merged {
		t.Fatalf("records %+v, want the two in order", us)
	}
	if us, err := UpdatesBetween(s, first.Merged, second.Merged); err != nil || len(us) != 1 || us[0].Merged != second.Merged {
		t.Fatalf("after the first merge: %+v, %v", us, err)
	}
}

// A discard to before a merge drops its record with its checkpoints.
func TestUpdateInTurnDiscardDropsTheRecord(t *testing.T) {
	b, s, src := inTurnCopy(t)
	if res, err := b.UpdateInTurn(s, "", at(src)); err != nil || !res.Clean {
		t.Fatalf("update: %+v, %v", res, err)
	}
	if err := b.RestoreTo(s, "start"); err != nil {
		t.Fatal(err)
	}
	if us := records(t, s); len(us) != 0 {
		t.Fatalf("records after the discard: %+v", us)
	}
	if done, err := FinishUpdates(s); err != nil || done != nil {
		t.Fatalf("finish after the discard: %+v, %v", done, err)
	}
}

// A file and a folder that swapped places in the folder come in so.
func TestUpdateInTurnFolderAndFileSwap(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "line1\n", "x": "a file\n", "gone/only.txt": "x\n"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}
	fixture(t, s.Dir, map[string]string{"a.txt": "OURS\n"})
	for _, p := range []string{"x", "gone"} {
		if err := os.RemoveAll(filepath.Join(src, p)); err != nil {
			t.Fatal(err)
		}
	}
	fixture(t, src, map[string]string{"x/child.txt": "in a folder now\n", "gone": "a file now\n"})
	res, err := b.UpdateInTurn(s, "", at(src))
	if err != nil || !res.Clean || res.Left != nil {
		t.Fatalf("update: %+v, %v", res, err)
	}
	wantFiles(t, s.Dir, map[string]string{"x/child.txt": "in a folder now\n", "gone": "a file now\n", "a.txt": "OURS\n"})
}

// A name whose case alone the folder changed comes in spelt so on a disk
// that takes the two for one (review R7, 2026-11-27).
func TestUpdateInTurnCaseOnlyRename(t *testing.T) {
	for _, tc := range []struct{ name, from, to, read string }{
		{"a file", "button.tsx", "Button.tsx", "Button.tsx"},
		{"a folder", "button", "Button", "Button/index.tsx"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := t.TempDir()
			caseBlind(t, src)
			files := map[string]string{"a.txt": "line1\n"}
			files[strings.Replace(tc.read, tc.to, tc.from, 1)] = "x\n"
			fixture(t, src, files)
			b, s := open(t, Copy, src)
			if !s.hasShadow() {
				t.Skip("the copy made no shadow repo on this disk")
			}
			fixture(t, s.Dir, map[string]string{"a.txt": "OURS\n"})
			if err := os.Rename(filepath.Join(src, tc.from), filepath.Join(src, tc.to)); err != nil {
				t.Fatal(err)
			}
			res, err := b.UpdateInTurn(s, "", at(src))
			if err != nil || !res.Clean || res.Left != nil {
				t.Fatalf("update: %+v, %v", res, err)
			}
			if got := onDisk(t, s.Dir); !slices.Contains(got, tc.read) {
				t.Fatalf("the copy holds %v, want %s spelt so", got, tc.read)
			}
			if read(t, filepath.Join(s.Dir, filepath.FromSlash(tc.read))) != "x\n" || read(t, filepath.Join(s.Dir, "a.txt")) != "OURS\n" {
				t.Fatal("a file's content was lost")
			}
		})
	}
}

// A mode the folder alone changed (a bit git cannot store) comes in, and a
// mode elsewhere is left.
func TestUpdateInTurnTakesTheFoldersModes(t *testing.T) {
	b, s, src := inTurnCopy(t)
	if err := os.Chmod(filepath.Join(src, "keep.txt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(s.Dir, "mid.txt"), 0o640); err != nil {
		t.Fatal(err)
	}
	if res, err := b.UpdateInTurn(s, "", at(src)); err != nil || !res.Clean {
		t.Fatalf("update: %+v, %v", res, err)
	}
	for p, want := range map[string]os.FileMode{"keep.txt": 0o600, "mid.txt": 0o640, "theirs.txt": 0o644} {
		fi, err := os.Stat(filepath.Join(s.Dir, p))
		if err != nil {
			t.Errorf("%s: %v", p, err)
		} else if fi.Mode().Perm() != want {
			t.Errorf("%s: mode %v, want %v", p, fi.Mode().Perm(), want)
		}
	}
}

// A folder of the copy replaced with a link to a folder outside it never
// lets an update write, remove or set a mode outside the copy: not in its
// first write, and not when a stopped one is finished (review rounds R2,
// R6, R7; review t_a0ad5e09395fba35 P1: finishing a merge that changed only
// a mode set it through the link). Every write goes through an os.Root.
func TestUpdateInTurnNeverLeavesTheCopy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		folder func(src string)
	}{
		{"a file under it changes", func(src string) { fixture(t, src, map[string]string{"d/x.txt": "theirs\n"}) }},
		{"a file is added under it", func(src string) { fixture(t, src, map[string]string{"d/new.txt": "theirs\n"}) }},
		{"a file under it is removed", func(src string) { os.Remove(filepath.Join(src, "d", "x.txt")) }},
		{"a mode under it changes", func(src string) { os.Chmod(filepath.Join(src, "d", "x.txt"), 0o600) }},
	} {
		for _, stopped := range []bool{false, true} {
			name := tc.name
			if stopped {
				name += ", finished after a stop"
			}
			t.Run(name, func(t *testing.T) {
				src := t.TempDir()
				fixture(t, src, map[string]string{"a.txt": "line1\n", "d/x.txt": "x\n"})
				b, s := open(t, Copy, src)
				if !s.hasShadow() {
					t.Skip("the copy made no shadow repo on this disk")
				}
				fixture(t, s.Dir, map[string]string{"a.txt": "OURS\n"})
				tc.folder(src)
				outside := t.TempDir()
				fixture(t, outside, map[string]string{"x.txt": "x\n"})
				// The link is made after the save, as a background process
				// would, so the save still holds d as a folder.
				swap := func(string) (string, bool) {
					d := filepath.Join(s.Dir, "d")
					if err := os.RemoveAll(d); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(outside, d); err != nil {
						t.Fatal(err)
					}
					return src, true
				}
				if stopped {
					stopWrite(t, func(p string) error {
						if p == "" {
							return errors.New("stopped")
						}
						return nil
					})
				}
				res, err := b.UpdateInTurn(s, "", swap)
				if stopped {
					if err == nil {
						t.Fatal("the stopped write answered no error")
					}
					testStopWrite = nil
					if _, err := FinishUpdates(s); err != nil {
						t.Fatalf("finish: %v", err)
					}
				} else if err != nil {
					t.Fatalf("update: %+v, %v", res, err)
				}
				if got := onDisk(t, outside); !slices.Equal(got, []string{"x.txt"}) || read(t, filepath.Join(outside, "x.txt")) != "x\n" {
					t.Fatalf("outside the copy after the update: %v", got)
				}
				if fi, err := os.Stat(filepath.Join(outside, "x.txt")); err != nil {
					t.Fatalf("the file outside the copy: %v", err)
				} else if fi.Mode().Perm() != 0o644 {
					t.Fatalf("the file outside the copy changed mode: %v", fi.Mode().Perm())
				}
				if fi, err := os.Lstat(filepath.Join(s.Dir, "d")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
					t.Fatalf("the link put in the copy is gone (%v)", err)
				}
			})
		}
	}
}

// beforeSwap sets testBeforeSwap for the test.
func beforeSwap(t *testing.T, f func(path string) error) {
	testBeforeSwap = f
	t.Cleanup(func() { testBeforeSwap = nil })
}

// wantNoStray checks the write left no file of its own name in the copy.
func wantNoStray(t *testing.T, s *Space) {
	t.Helper()
	for _, p := range onDisk(t, s.Dir) {
		if strings.Contains(p, ".agentbus-") {
			t.Errorf("the write left %s in the copy", p)
		}
	}
}

// A line a background process and the folder both changed is joined under
// the labels an apply refuses a file for (review t_01925b554b2df94b P1: the
// writer's own labels, yours and update, were ones Apply does not know, so
// an agent could leave them and Apply would write them into the person's
// folder). workspace.HasMergeMarkers is what Apply refuses a file by
// (connector, TestApplyRefusesMergeMarkers), and the file is named
// unresolved, which is what makes Apply look.
func TestUpdateInTurnLeftMarkersAreOnesApplyRefuses(t *testing.T) {
	b, s, src := inTurnCopy(t)
	background := func(string) (string, bool) {
		fixture(t, s.Dir, map[string]string{"a.txt": "OURS\nline2\nBACKGROUND\n"}) // the folder's line too
		return src, true
	}
	res, err := b.UpdateInTurn(s, "", background)
	if err != nil || !res.Clean {
		t.Fatalf("update: %+v, %v", res, err)
	}
	got := read(t, filepath.Join(s.Dir, "a.txt"))
	if !strings.Contains(got, "BACKGROUND") || !strings.Contains(got, "THEIRS") {
		t.Fatalf("a.txt = %q, want both sides", got)
	}
	if marked, err := workspace.HasMergeMarkers(strings.NewReader(got)); err != nil || !marked {
		t.Fatalf("a.txt = %q: an apply would not refuse it (%v)", got, err)
	}
	if !slices.Contains(res.Unresolved, "a.txt") {
		t.Fatalf("unresolved %v, want a.txt named so an apply looks", res.Unresolved)
	}
	// Finished again, it is not joined twice.
	if _, err := FinishUpdates(s); err != nil || read(t, filepath.Join(s.Dir, "a.txt")) != got {
		t.Fatalf("a second finish changed the joined file (%v)", err)
	}
}

// A background process writes a file at the last moment: after the writer
// looked at it, with the new file ready beside it (review t_01925b554b2df94b
// P1: the rename then replaced the file, and that write was gone, unnamed).
// The swap puts the merge's file in place and hands back the one that was
// there: it differs from the save, so its content is kept in the copy's
// private git and the path named. It never is a file of the copy (review
// t_7b7c2e9633cc2ce5 P2: kept beside the file, an agent that ignored it
// had it applied into the person's folder as its own work): the copy holds
// no file but the turn's and the merge's, and the turn's own changes after
// the merge are that one path at most.
func TestUpdateInTurnKeepsAWriteMadeAtTheSwap(t *testing.T) {
	for _, tc := range []struct {
		name, path, late string
		folder           func(src, copy string)
		want             string // the path after; "" when the merge removes it
	}{
		{"a file the merge changes", "a.txt", "written at the last moment\n", func(string, string) {}, "OURS\nline2\nTHEIRS\n"},
		{"a file the merge adds", "theirs.txt", "made at the last moment\n", func(string, string) {}, "yours\n"},
		{"a file the merge removes", "keep.txt", "written at the last moment\n",
			// The turn left keep.txt as it was, and the folder removed it.
			func(src, copy string) {
				fixture(t, copy, map[string]string{"keep.txt": "k\n"})
				os.Remove(filepath.Join(src, "keep.txt"))
			}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, s, src := inTurnCopy(t)
			tc.folder(src, s.Dir)
			beforeSwap(t, func(p string) error {
				if p == tc.path {
					fixture(t, s.Dir, map[string]string{tc.path: tc.late})
				}
				return nil
			})
			res, err := b.UpdateInTurn(s, "", at(src))
			if err != nil || !res.Clean {
				t.Fatalf("update: %+v, %v", res, err)
			}
			if len(res.Kept) != 1 || res.Kept[0].Path != tc.path {
				t.Fatalf("kept %+v, want what %s held", res.Kept, tc.path)
			}
			if got := readKept(t, s, res.Kept[0]); got != tc.late {
				t.Fatalf("the kept content = %q, want the late write %q", got, tc.late)
			}
			if !slices.Contains(res.Left, tc.path) || !slices.Contains(res.Unresolved, tc.path) {
				t.Fatalf("left %v, unresolved %v; want %s named", res.Left, res.Unresolved, tc.path)
			}
			if tc.want == "" {
				if _, err := os.Lstat(filepath.Join(s.Dir, tc.path)); !os.IsNotExist(err) {
					t.Fatalf("%s is still there (%v)", tc.path, err)
				}
			} else if got := read(t, filepath.Join(s.Dir, tc.path)); got != tc.want {
				t.Fatalf("%s = %q, want the merge's %q", tc.path, got, tc.want)
			}
			if us := records(t, s); len(us) != 1 || !slices.Equal(us[0].Kept, res.Kept) {
				t.Fatalf("the record: %+v, want the kept content in it", us)
			}
			wantNoStray(t, s)
			for _, f := range onDisk(t, s.Dir) {
				if strings.Contains(f, "agentbus") || strings.Contains(f, res.Kept[0].Blob) {
					t.Errorf("the copy holds %s: what is kept must not be a file of it", f)
				}
			}
			end, err := b.Checkpoint(s, "end")
			if err != nil {
				t.Fatal(err)
			}
			if got := diffNames(t, b, s, res.Merged, end.Name); len(got) != 0 {
				t.Fatalf("after the merge the turn's own changes are %v, want none: an apply would carry them", got)
			}
		})
	}
}

// The runner stops with a path's new file ready and not yet in place. The
// path holds, whole, what it held: nothing was written into it (review
// t_01925b554b2df94b P1: a joined file was written over the only copy of a
// background edit, so a stop mid-write lost it; P2: a link was removed
// before the new one was made, so a stop between left it missing, and the
// turn showed a deletion the agent never made). The finish then puts it in
// place, and leaves no file of its own.
func TestUpdateInTurnStopAtTheSwapLosesNothing(t *testing.T) {
	t.Run("a joined file", func(t *testing.T) {
		b, s, src := inTurnCopy(t)
		const late = "OURS\nline2\nBACKGROUND\n"
		background := func(string) (string, bool) {
			fixture(t, s.Dir, map[string]string{"a.txt": late})
			return src, true
		}
		beforeSwap(t, func(p string) error {
			if p == "a.txt" {
				return errors.New("stopped")
			}
			return nil
		})
		if _, err := b.UpdateInTurn(s, "", background); err == nil {
			t.Fatal("the stopped write answered no error")
		}
		testBeforeSwap = nil
		if got := read(t, filepath.Join(s.Dir, "a.txt")); got != late {
			t.Fatalf("at the stop a.txt = %q, want the background's edit whole", got)
		}
		done, err := FinishUpdates(s)
		if err != nil || len(done) != 1 || !slices.Equal(done[0].Left, []string{"a.txt"}) || done[0].Kept != nil {
			t.Fatalf("finish: %+v, %v", done, err)
		}
		if got := read(t, filepath.Join(s.Dir, "a.txt")); !strings.Contains(got, "BACKGROUND") || !strings.Contains(got, "THEIRS") {
			t.Fatalf("a.txt = %q, want both sides", got)
		}
		wantNoStray(t, s)
	})
	t.Run("a link", func(t *testing.T) {
		src := t.TempDir()
		fixture(t, src, map[string]string{"a.txt": "line1\n", "b.txt": "b\n"})
		if err := os.Symlink("a.txt", filepath.Join(src, "link")); err != nil {
			t.Fatal(err)
		}
		b, s := open(t, Copy, src)
		if !s.hasShadow() {
			t.Skip("the copy made no shadow repo on this disk")
		}
		fixture(t, s.Dir, map[string]string{"mine.txt": "mine\n"})
		os.Remove(filepath.Join(src, "link"))
		if err := os.Symlink("b.txt", filepath.Join(src, "link")); err != nil {
			t.Fatal(err)
		}
		beforeSwap(t, func(p string) error {
			if p == "link" {
				return errors.New("stopped")
			}
			return nil
		})
		if _, err := b.UpdateInTurn(s, "", at(src)); err == nil {
			t.Fatal("the stopped write answered no error")
		}
		testBeforeSwap = nil
		if target, err := os.Readlink(filepath.Join(s.Dir, "link")); err != nil || target != "a.txt" {
			t.Fatalf("at the stop the link = %q (%v), want the old one still there", target, err)
		}
		done, err := FinishUpdates(s)
		if err != nil || len(done) != 1 || done[0].Left != nil || done[0].Kept != nil {
			t.Fatalf("finish: %+v, %v", done, err)
		}
		if target, err := os.Readlink(filepath.Join(s.Dir, "link")); err != nil || target != "b.txt" {
			t.Fatalf("the link = %q (%v), want the folder's", target, err)
		}
		// The turn's own edits hold no deletion of the link.
		end, err := b.Checkpoint(s, "end")
		if err != nil {
			t.Fatal(err)
		}
		if got := diffNames(t, b, s, done[0].Merged, end.Name); len(got) != 0 {
			t.Fatalf("after the merge the turn changed %v, want nothing", got)
		}
		wantNoStray(t, s)
	})
}

// A copy on a disk that cannot swap two files in one step gets no update:
// it is refused before anything is saved or written, never done by a write
// that could lose a change.
func TestUpdateInTurnRefusedWithoutASwap(t *testing.T) {
	b, s, src := inTurnCopy(t)
	swapRename = func(*os.File, string, *os.File, string) error { return syscall.ENOTSUP }
	t.Cleanup(func() { swapRename = renameSwap })
	before := names(t, b, s)
	if _, err := b.UpdateInTurn(s, "", at(src)); !errors.Is(err, ErrNoSwap) {
		t.Fatalf("update: %v, want ErrNoSwap", err)
	}
	if got := names(t, b, s); !slices.Equal(got, before) {
		t.Fatalf("checkpoints %v, want none made (%v)", got, before)
	}
	wantFiles(t, s.Dir, map[string]string{"a.txt": "OURS\nline2\nline3\n", "mid.txt": "made mid-turn\n"})
	if _, err := os.Lstat(filepath.Join(s.Dir, "theirs.txt")); !os.IsNotExist(err) {
		t.Fatalf("theirs.txt was written (%v)", err)
	}
	wantNoStray(t, s)
}

// readKept reads what an update kept, as the runner does for its note.
func readKept(t *testing.T, s *Space, k Kept) string {
	t.Helper()
	out, err := KeptContent(s, k)
	if err != nil {
		t.Fatalf("kept %+v: %v", k, err)
	}
	return string(out)
}

// The write keeps one path's content and then stops at a later path (review
// t_7b7c2e9633cc2ce5 P2: the kept name lived in the writer's memory until
// the whole write ended, so the finish, which found the first path done,
// never named it). The record holds it from the moment it is kept: the
// finish names the path and its content, and the content can be read.
func TestUpdateInTurnStopKeepsWhatWasKept(t *testing.T) {
	b, s, src := inTurnCopy(t)
	const late = "written at the last moment\n"
	beforeSwap(t, func(p string) error {
		if p == "a.txt" {
			fixture(t, s.Dir, map[string]string{"a.txt": late})
		}
		return nil
	})
	stopWrite(t, func(p string) error {
		if p == "theirs.txt" {
			return errors.New("stopped")
		}
		return nil
	})
	if _, err := b.UpdateInTurn(s, "", at(src)); err == nil {
		t.Fatal("the stopped write answered no error")
	}
	testBeforeSwap, testStopWrite = nil, nil
	wantNoStray(t, s)
	done, err := FinishUpdates(s)
	if err != nil || len(done) != 1 {
		t.Fatalf("finish: %+v, %v", done, err)
	}
	u := done[0]
	if len(u.Kept) != 1 || u.Kept[0].Path != "a.txt" || readKept(t, s, u.Kept[0]) != late {
		t.Fatalf("the finished record keeps %+v, want what a.txt held", u.Kept)
	}
	if !slices.Contains(u.Left, "a.txt") || !slices.Contains(u.Unresolved, "a.txt") {
		t.Fatalf("left %v, unresolved %v; want a.txt named", u.Left, u.Unresolved)
	}
	wantFiles(t, s.Dir, map[string]string{"a.txt": "OURS\nline2\nTHEIRS\n", "theirs.txt": "yours\n"})
	// A discard of the update drops what it kept with it.
	if err := b.RestoreTo(s, "start"); err != nil {
		t.Fatal(err)
	}
	if out, _ := s.shadowGit(context.Background(), "for-each-ref", "--format=%(refname)", keptRefs); len(out) != 0 {
		t.Fatalf("after the discard the private git still keeps %s", out)
	}
}

// A file's exact mode is part of what the write compares (review
// t_7b7c2e9633cc2ce5 P2: only the executable bit was read, so a mode a
// process set after the save looked unchanged, and the merge's mode was
// set over it, widening a file made private). A mode changed since the
// save is a change: the path keeps it and is named.
func TestUpdateInTurnKeepsAModeChangedSince(t *testing.T) {
	perm := func(t *testing.T, p string) os.FileMode {
		t.Helper()
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode().Perm()
	}
	t.Run("before the write", func(t *testing.T) {
		b, s, src := inTurnCopy(t)
		file := filepath.Join(s.Dir, "a.txt")
		background := func(string) (string, bool) {
			if err := os.Chmod(file, 0o400); err != nil {
				t.Fatal(err)
			}
			return src, true
		}
		res, err := b.UpdateInTurn(s, "", background)
		if err != nil || !res.Clean {
			t.Fatalf("update: %+v, %v", res, err)
		}
		if got := perm(t, file); got != 0o400 {
			t.Fatalf("a.txt's mode = %o, want the 0400 set since the save", got)
		}
		if got := read(t, file); got != "OURS\nline2\nTHEIRS\n" {
			t.Fatalf("a.txt = %q, want the folder's change taken in", got)
		}
		if !slices.Contains(res.Left, "a.txt") || res.Kept != nil {
			t.Fatalf("left %v, kept %+v; want a.txt named and nothing kept", res.Left, res.Kept)
		}
		wantNoStray(t, s)
	})
	t.Run("the merge changes the mode alone", func(t *testing.T) {
		src := t.TempDir()
		fixture(t, src, map[string]string{"a.txt": "line1\n"})
		if err := os.Chmod(filepath.Join(src, "a.txt"), 0o600); err != nil {
			t.Fatal(err)
		}
		b, s := open(t, Copy, src)
		if !s.hasShadow() {
			t.Skip("the copy made no shadow repo on this disk")
		}
		file := filepath.Join(s.Dir, "a.txt")
		if got := perm(t, file); got != 0o600 {
			t.Skipf("the copy's a.txt is %o, not the folder's 0600", got)
		}
		if err := os.Chmod(filepath.Join(src, "a.txt"), 0o644); err != nil {
			t.Fatal(err)
		}
		background := func(string) (string, bool) {
			if err := os.Chmod(file, 0o400); err != nil {
				t.Fatal(err)
			}
			return src, true
		}
		res, err := b.UpdateInTurn(s, "", background)
		if err != nil || !res.Clean {
			t.Fatalf("update: %+v, %v", res, err)
		}
		if got := perm(t, file); got != 0o400 {
			t.Fatalf("a.txt's mode = %o, want the 0400 set since the save, not the folder's wider one", got)
		}
		if !slices.Contains(res.Left, "a.txt") {
			t.Fatalf("left %v, want a.txt named", res.Left)
		}
		wantNoStray(t, s)
	})
	t.Run("at the swap", func(t *testing.T) {
		b, s, src := inTurnCopy(t)
		file := filepath.Join(s.Dir, "a.txt")
		beforeSwap(t, func(p string) error {
			if p == "a.txt" {
				return os.Chmod(file, 0o400)
			}
			return nil
		})
		res, err := b.UpdateInTurn(s, "", at(src))
		if err != nil || !res.Clean {
			t.Fatalf("update: %+v, %v", res, err)
		}
		if len(res.Kept) != 1 || res.Kept[0].Path != "a.txt" || res.Kept[0].Mode != "0400" {
			t.Fatalf("kept %+v, want a.txt with its mode 0400", res.Kept)
		}
		if !slices.Contains(res.Left, "a.txt") {
			t.Fatalf("left %v, want a.txt named", res.Left)
		}
		wantNoStray(t, s)
	})
}

// A merge that changes a file's mode alone puts it in place by the swap,
// with the mode, where nothing changed since.
func TestUpdateInTurnTakesAModeChange(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "line1\n"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}
	fixture(t, s.Dir, map[string]string{"mine.txt": "mine\n"})
	if err := os.Chmod(filepath.Join(src, "a.txt"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := b.UpdateInTurn(s, "", at(src))
	if err != nil || !res.Clean || res.Left != nil || res.Kept != nil {
		t.Fatalf("update: %+v, %v", res, err)
	}
	fi, err := os.Lstat(filepath.Join(s.Dir, "a.txt"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("a.txt: %v (%v), want the folder's 0600", fi.Mode().Perm(), err)
	}
	wantFiles(t, s.Dir, map[string]string{"a.txt": "line1\n"})
	wantNoStray(t, s)
}

// staged are the names in s's staging folder.
func staged(t *testing.T, s *Space) []string {
	t.Helper()
	es, err := os.ReadDir(s.updateStageDir())
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

// A file with a name near the disk's limit is taken in (review
// t_b45feab93536ff97 P2: the new file was made beside the path under the
// path's name with a suffix, 264 bytes for a 230-byte name, so the update
// failed after its merge was recorded, every finish failed the same way,
// and later turns were refused). Staged names are short whatever the
// path's.
func TestUpdateInTurnTakesALongName(t *testing.T) {
	long := strings.Repeat("n", 226) + ".txt" // 230 bytes
	b, s, src := inTurnCopy(t)
	fixture(t, src, map[string]string{long: "from the folder\n", "sub/" + long: "deeper\n"})
	res, err := b.UpdateInTurn(s, "", at(src))
	if err != nil || !res.Clean || res.Left != nil {
		t.Fatalf("update: %+v, %v", res, err)
	}
	wantFiles(t, s.Dir, map[string]string{long: "from the folder\n", "sub/" + long: "deeper\n", "a.txt": "OURS\nline2\nTHEIRS\n"})
	// And changed again by the folder: swapped in over the one there.
	fixture(t, src, map[string]string{long: "changed\n"})
	res2, err := b.UpdateInTurn(s, res.Theirs, at(src))
	if err != nil || !res2.Clean || res2.Left != nil {
		t.Fatalf("second update: %+v, %v", res2, err)
	}
	wantFiles(t, s.Dir, map[string]string{long: "changed\n"})
	if done, err := FinishUpdates(s); err != nil || len(done) != 0 {
		t.Fatalf("finish: %+v, %v", done, err)
	}
	if left := staged(t, s); len(left) != 0 {
		t.Fatalf("the staging folder holds %v", left)
	}
}

// Nothing of AgentBus's own is ever a file of the copy, at any moment of
// an update's write (review t_b45feab93536ff97 P1: a new file staged
// beside its path could be left in the copy, where the turn's end took it
// for the agent's work and an apply wrote it into the person's folder).
// With every new file staged and not yet in place, when the write stops
// there, when a file is written at the last moment, and when all is done,
// the copy holds only names of the turn's and the folder's: new and
// displaced files are in the staging folder, outside it.
func TestUpdateInTurnStagesNothingInTheCopy(t *testing.T) {
	b, s, src := inTurnCopy(t)
	fixture(t, s.Dir, map[string]string{"keep.txt": "k\n"}) // as the folder has it: the removal below is clean
	os.Remove(filepath.Join(src, "keep.txt"))
	if err := os.Symlink("a.txt", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	fixture(t, src, map[string]string{"sub/new.txt": "new\n"})
	allowed := map[string]bool{}
	for _, p := range append(onDisk(t, s.Dir), onDisk(t, src)...) {
		allowed[p] = true
	}
	looks, sawStaged := 0, false
	look := func(when string) {
		t.Helper()
		looks++
		for _, p := range onDisk(t, s.Dir) {
			if !allowed[p] {
				t.Errorf("%s: the copy holds %s, a name of neither the turn nor the folder", when, p)
			}
		}
		for _, n := range staged(t, s) {
			sawStaged = true
			if _, err := os.Lstat(filepath.Join(s.Dir, n)); err == nil {
				t.Errorf("%s: the staged name %s is in the copy", when, n)
			}
		}
	}
	stop := "sub/new.txt"
	beforeSwap(t, func(p string) error {
		look("before the swap of " + p)
		if p == "a.txt" {
			fixture(t, s.Dir, map[string]string{"a.txt": "written at the last moment\n"})
		}
		if p == stop {
			return errors.New("stopped")
		}
		return nil
	})
	if _, err := b.UpdateInTurn(s, "", at(src)); err == nil {
		t.Fatal("the stopped write answered no error")
	}
	look("after the stop")
	if !sawStaged {
		t.Fatal("no file was ever staged: the test saw nothing")
	}
	// The turn's end, taken now, holds no name of AgentBus's.
	end, err := b.Checkpoint(s, "end")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range diffNames(t, b, s, "start", end.Name) {
		if !allowed[p] {
			t.Errorf("the turn's end holds %s", p)
		}
	}
	stop = ""
	done, err := FinishUpdates(s)
	if err != nil || len(done) != 1 || len(done[0].Kept) != 1 {
		t.Fatalf("finish: %+v, %v", done, err)
	}
	look("after the finish")
	if looks < 5 {
		t.Fatalf("the copy was looked at %d times", looks)
	}
	if left := staged(t, s); len(left) != 0 {
		t.Fatalf("after the finish the staging folder holds %v", left)
	}
	if strings.HasPrefix(s.updateStageDir()+string(filepath.Separator), s.Dir+string(filepath.Separator)) {
		t.Fatalf("the staging folder %s is inside the copy %s", s.updateStageDir(), s.Dir)
	}
}

// A staging folder on another disk than the copy gets no update: refused
// before anything is saved or written.
func TestUpdateInTurnRefusedWhenStagingIsOnAnotherDisk(t *testing.T) {
	b, s, src := inTurnCopy(t)
	diskID = func(p string) (uint64, error) {
		if p == s.Dir {
			return 1, nil
		}
		return 2, nil
	}
	t.Cleanup(func() { diskID = diskOf })
	before := names(t, b, s)
	if _, err := b.UpdateInTurn(s, "", at(src)); !errors.Is(err, ErrNoSwap) {
		t.Fatalf("update: %v, want ErrNoSwap", err)
	}
	if got := names(t, b, s); !slices.Equal(got, before) {
		t.Fatalf("checkpoints %v, want none made (%v)", got, before)
	}
	wantFiles(t, s.Dir, map[string]string{"a.txt": "OURS\nline2\nline3\n"})
	wantNoStray(t, s)
}

// The folder puts a file where a folder was. The write stops after it
// moved the folder's last file out and before it cleared the folder (review
// t_70c9460fe2ee1884 P1: the finish found that removal done, so it never
// cleared the folder, could not place the file over it, and the turn's end
// took the missing file for the agent's removal, which an apply would have
// made in the person's folder). A finish never goes on from where the write
// stopped: it drives every path of the merge to the merge's state again,
// the folders above a removed path too.
func TestUpdateInTurnFinishPlacesAFileWhereAFolderWas(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "line1\n", "d/child.txt": "child\n"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}
	fixture(t, s.Dir, map[string]string{"mine.txt": "mine\n"})
	if err := os.RemoveAll(filepath.Join(src, "d")); err != nil {
		t.Fatal(err)
	}
	fixture(t, src, map[string]string{"d": "a file now\n"})
	testAfterMove = func(p string) error {
		if p == "d/child.txt" {
			return errors.New("stopped")
		}
		return nil
	}
	t.Cleanup(func() { testAfterMove = nil })
	if _, err := b.UpdateInTurn(s, "", at(src)); err == nil {
		t.Fatal("the stopped write answered no error")
	}
	testAfterMove = nil
	if fi, err := os.Lstat(filepath.Join(s.Dir, "d")); err != nil || !fi.IsDir() {
		t.Fatalf("at the stop d is %v (%v), want the emptied folder still there", fi, err)
	}
	done, err := FinishUpdates(s)
	if err != nil || len(done) != 1 || done[0].Left != nil {
		t.Fatalf("finish: %+v, %v", done, err)
	}
	wantFiles(t, s.Dir, map[string]string{"d": "a file now\n", "mine.txt": "mine\n"})
	// The turn's own changes after the merge hold no removal of d.
	end, err := b.Checkpoint(s, "end")
	if err != nil {
		t.Fatal(err)
	}
	if got := diffNames(t, b, s, done[0].Merged, end.Name); len(got) != 0 {
		t.Fatalf("after the merge the turn changed %v, want nothing", got)
	}
	wantNoStray(t, s)
}

// An empty folder where the merge has a file is nothing, as git has it: it
// goes and the file is placed. One that holds a file stays, and the path is
// named.
func TestUpdateInTurnAnEmptyFolderInTheWayGoes(t *testing.T) {
	b, s, src := inTurnCopy(t)
	if err := os.Mkdir(filepath.Join(s.Dir, "theirs.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := b.UpdateInTurn(s, "", at(src))
	if err != nil || !res.Clean || res.Left != nil {
		t.Fatalf("update: %+v, %v", res, err)
	}
	wantFiles(t, s.Dir, map[string]string{"theirs.txt": "yours\n"})

	b, s, src = inTurnCopy(t)
	fixture(t, s.Dir, map[string]string{"theirs.txt/inside.txt": "the agent's\n"})
	res, err = b.UpdateInTurn(s, "", at(src))
	if err != nil {
		t.Fatalf("update: %+v, %v", res, err)
	}
	wantFiles(t, s.Dir, map[string]string{"theirs.txt/inside.txt": "the agent's\n"})
}

// Every path the write leaves as it was is in the merge's record with what
// it held then, named as a changeset names a file's content (review
// t_684236f439a9624e P1: the record named the path and nothing an apply
// could check, so the copy's difference there was applied as the session's
// own work). A file changed since the save, joined or not; a folder in the
// way, which holds no file; and what a finish after a stop leaves, the same.
func TestUpdateInTurnRecordsWhatItLeft(t *testing.T) {
	sum := func(content string) string {
		h := sha256.Sum256([]byte(content))
		return hex.EncodeToString(h[:])
	}
	b, s, src := inTurnCopy(t)
	fixture(t, src, map[string]string{"bin.dat": "\x00folder\x01", "cache": "a file now\n"})
	const late = "OURS\nline2\nBACKGROUND\n"
	background := func(string) (string, bool) {
		fixture(t, s.Dir, map[string]string{"a.txt": late, "bin.dat": "\x00mine\x02", "cache/output.tmp": "tmp\n"})
		return src, true
	}
	res, err := b.UpdateInTurn(s, "", background)
	if err != nil || !res.Clean {
		t.Fatalf("update: %+v, %v", res, err)
	}
	if want := []string{"a.txt", "bin.dat", "cache"}; !slices.Equal(res.Left, want) || !slices.Equal(res.Unresolved, want) {
		t.Fatalf("left %v, unresolved %v; want %v", res.Left, res.Unresolved, want)
	}
	us := records(t, s)
	if len(us) != 1 {
		t.Fatalf("records: %+v", us)
	}
	want := map[string]string{"a.txt": sum(read(t, filepath.Join(s.Dir, "a.txt"))), "bin.dat": sum("\x00mine\x02"), "cache": ""}
	if got := us[0].LeftAs; !maps.Equal(got, want) {
		t.Fatalf("the record holds %v, want %v", got, want)
	}
	if !strings.Contains(read(t, filepath.Join(s.Dir, "a.txt")), "BACKGROUND") {
		t.Fatal("a.txt lost the background's edit")
	}
}

// A prune that stopped after it removed the last update record left that
// update's kept content behind. The next prune removes it, though no record
// is left (CodeRabbit, 2026-11-30: a prune with no records returned at
// once, so the kept content stayed pinned for good).
func TestUpdatePruneRemovesKeptContentWithNoRecordLeft(t *testing.T) {
	b, s, _ := inTurnCopy(t)
	ctx := context.Background()
	blob, err := s.writeBlob(ctx, []byte("kept\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.shadowGit(ctx, "update-ref", keptRefs+"0123456789abcdef/0", blob); err != nil {
		t.Fatal(err)
	}
	if err := b.RestoreTo(s, "start"); err != nil {
		t.Fatal(err)
	}
	if out, _ := s.shadowGit(ctx, "for-each-ref", "--format=%(refname)", keptRefs); len(out) != 0 {
		t.Fatalf("the prune left %s", out)
	}
}

// A discard whose update cleanup fails drops no checkpoint: the refs of the
// turns it would drop are all still there, so the failed discard keeps them
// un-discarded and can be tried again whole (CodeRabbit, 2026-11-30: the
// checkpoint refs went first, then the cleanup failed, and RestoreTo
// answered an error for a discard that had dropped them).
func TestUpdateDiscardThatFailsKeepsItsCheckpoints(t *testing.T) {
	b, s, _ := inTurnCopy(t)
	ctx := context.Background()
	if _, err := b.Checkpoint(s, "later"); err != nil {
		t.Fatal(err)
	}
	// A record the cleanup cannot read.
	blob, err := s.writeBlob(ctx, []byte("not a record"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.shadowGit(ctx, "update-ref", updateRefs+"0123456789abcdef", blob); err != nil {
		t.Fatal(err)
	}
	fixture(t, s.Dir, map[string]string{"b.txt": "only in the copy\n\x00original bytes\n"})
	beforeCopy, beforeState := stateUnder(t, s.Root), stateUnder(t, s.state())
	if err := b.RestoreTo(s, "start"); err == nil {
		t.Fatal("the discard answered no error")
	}
	sameTree(t, "failed Discard working files", s.Root, beforeCopy)
	sameTree(t, "failed Discard checkpoint metadata", s.state(), beforeState)
	if out, _ := s.shadowGit(ctx, "for-each-ref", "--format=%(refname)", "refs/checkpoints/later"); len(out) == 0 {
		t.Fatal("the failed discard dropped the checkpoint of a later turn")
	}
	// Once the record can be read, the same discard goes through.
	if _, err := s.shadowGit(ctx, "update-ref", "-d", updateRefs+"0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	if err := b.RestoreTo(s, "start"); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(s.Dir, "b.txt")) != "<missing>" {
		t.Fatal("successful retry did not discard b.txt")
	}
	if out, _ := s.shadowGit(ctx, "for-each-ref", "--format=%(refname)", "refs/checkpoints/later"); len(out) != 0 {
		t.Fatalf("after the discard: %s", out)
	}
}

// The write reads each file's content once, one at a time (CodeRabbit,
// 2026-11-30: every path's blob was read into memory at once, one copy per
// path, so many paths sharing a large file, or many large files, could use
// up the runner's memory, in the update and again in its finish). A finish
// that writes a hundred paths sharing one 1 MiB file allocates about one
// copy of it, not a hundred.
func TestUpdateInTurnReadsEachBlobOnce(t *testing.T) {
	b, s, src := inTurnCopy(t)
	big := strings.Repeat("0123456789abcdef", 1<<16) // 1 MiB
	files := map[string]string{}
	for i := range 100 {
		files[fmt.Sprintf("big/%03d.txt", i)] = big
	}
	fixture(t, src, files)
	stopWrite(t, func(string) error { return errors.New("stopped") })
	if _, err := b.UpdateInTurn(s, "", at(src)); err == nil {
		t.Fatal("the stopped write answered no error")
	}
	testStopWrite = nil
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	done, err := FinishUpdates(s)
	runtime.ReadMemStats(&after)
	if err != nil || len(done) != 1 {
		t.Fatalf("finish: %+v, %v", done, err)
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 24<<20 {
		t.Fatalf("the finish allocated %d MiB for 100 paths of one 1 MiB file", got>>20)
	}
	if got := read(t, filepath.Join(s.Dir, "big", "042.txt")); got != big {
		t.Fatalf("big/042.txt holds %d bytes", len(got))
	}
}

// A folder the agent made read-only before it asked for the update: the
// write cannot change the paths in it (CodeRabbit, 2026-11-30: the swap
// failed, every finish repeated it, and the turn's end checkpoint could not
// be taken). Those paths are left as they are and named, the folder's mode
// is never widened, the rest of the merge goes in, and nothing is left to
// finish.
func TestUpdateInTurnLeavesAPathTheCopyRefuses(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes into a read-only folder")
	}
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "line1\n", "d/x.txt": "x\n"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}
	if _, err := b.Checkpoint(s, "start"); err != nil {
		t.Fatal(err)
	}
	fixture(t, src, map[string]string{"d/x.txt": "x from the folder\n", "d/new.txt": "new\n", "theirs.txt": "yours\n"})
	ro := filepath.Join(s.Dir, "d")
	if err := os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(ro, 0o755) })
	res, err := b.UpdateInTurn(s, "", at(src))
	if err != nil || !res.Clean {
		t.Fatalf("update: %+v, %v", res, err)
	}
	if want := []string{"d/new.txt", "d/x.txt"}; !slices.Equal(res.Left, want) {
		t.Fatalf("left %v, want %v", res.Left, want)
	}
	if fi, err := os.Stat(ro); err != nil {
		t.Fatal(err)
	} else if fi.Mode().Perm() != 0o555 {
		t.Fatalf("the folder's mode became %v", fi.Mode().Perm())
	}
	wantFiles(t, s.Dir, map[string]string{"a.txt": "line1\n", "d/x.txt": "x\n", "theirs.txt": "yours\n"})
	if done, err := FinishUpdates(s); err != nil || len(done) != 0 {
		t.Fatalf("finish after: %+v, %v, want nothing left to finish", done, err)
	}
	if _, err := b.Checkpoint(s, "end"); err != nil {
		t.Fatalf("the end checkpoint: %v", err)
	}
}

// A permission refused in AgentBus's own staging folder is not the copy
// refusing a path: the write stops, with nothing left out, and is finished
// once the folder can be written again.
func TestUpdateInTurnStopsWhenItsOwnFolderRefuses(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes into a read-only folder")
	}
	b, s, src := inTurnCopy(t)
	stage := s.updateStageDir()
	stopWrite(t, func(string) error { return os.Chmod(stage, 0o500) })
	t.Cleanup(func() { os.Chmod(stage, 0o700) })
	res, err := b.UpdateInTurn(s, "", at(src))
	if err == nil {
		t.Fatalf("the update answered %+v and no error", res)
	}
	testStopWrite = nil
	if err := os.Chmod(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	done, err := FinishUpdates(s)
	if err != nil || len(done) != 1 || len(done[0].Left) != 0 {
		t.Fatalf("finish: %+v, %v; want it whole with nothing left", done, err)
	}
	wantFiles(t, s.Dir, map[string]string{"theirs.txt": "yours\n", "a.txt": "OURS\nline2\nTHEIRS\n"})
}

// What an update left at a path is what the path held when the write left
// it (CodeRabbit, 2026-11-30: it was read when the whole write ended, so a
// write that stopped after it left a file, and was finished after the agent
// had resolved that file, recorded the resolution as what the update left,
// and an apply refused the agent's own fix).
func TestUpdateInTurnLeftAsIsWhenTheWriteLeftIt(t *testing.T) {
	sum := func(content string) string {
		h := sha256.Sum256([]byte(content))
		return hex.EncodeToString(h[:])
	}
	b, s, src := inTurnCopy(t)
	fixture(t, src, map[string]string{"bin.dat": "\x00folder\x01", "zz.txt": "after\n"})
	const mine = "\x00mine\x02"
	changedSince := func(string) (string, bool) {
		fixture(t, s.Dir, map[string]string{"bin.dat": mine})
		return src, true
	}
	stopWrite(t, func(p string) error {
		if p == "zz.txt" {
			return errors.New("stopped")
		}
		return nil
	})
	if _, err := b.UpdateInTurn(s, "", changedSince); err == nil {
		t.Fatal("the stopped write answered no error")
	}
	testStopWrite = nil
	if got := read(t, filepath.Join(s.Dir, "bin.dat")); got != mine {
		t.Fatalf("bin.dat = %q at the stop, want it left as it was", got)
	}
	// The agent resolves it before the write is finished.
	fixture(t, s.Dir, map[string]string{"bin.dat": "\x00resolved\x03"})
	done, err := FinishUpdates(s)
	if err != nil || len(done) != 1 {
		t.Fatalf("finish: %+v, %v", done, err)
	}
	if got := done[0].LeftAs["bin.dat"]; got != sum(mine) {
		t.Fatalf("the record says the update left %q, want the hash of what the write left (%q)", got, sum(mine))
	}
}

// An update a turn left part way is finished before the next one merges,
// and that merge starts from the folder as the finished one read it, not
// from the older base the caller named (CodeRabbit, 2026-11-30: the folder
// had a=0, the stopped update read a=1, and the folder went back to a=0 and
// added b; merging from a=0 took a=1 for the session's own work, so the
// folder's undo was lost). Between turns and in a turn both.
func TestUpdateAfterAFinishMergesFromWhatItRead(t *testing.T) {
	for _, between := range []bool{true, false} {
		name := "in a turn"
		if between {
			name = "between turns"
		}
		t.Run(name, func(t *testing.T) {
			src := t.TempDir()
			fixture(t, src, map[string]string{"a.txt": "0\n"})
			b, s := open(t, Copy, src)
			if !s.hasShadow() {
				t.Skip("the copy made no shadow repo on this disk")
			}
			fixture(t, src, map[string]string{"a.txt": "1\n"})
			stopWrite(t, func(string) error { return errors.New("stopped") })
			if _, err := b.UpdateInTurn(s, "", at(src)); err == nil {
				t.Fatal("the stopped write answered no error")
			}
			testStopWrite = nil
			fixture(t, src, map[string]string{"a.txt": "0\n", "b.txt": "b\n"})
			var res UpdateResult
			var err error
			if between {
				res, err = b.UpdateFrom(s, "", at(src), true)
			} else {
				res, err = b.UpdateInTurn(s, "", at(src))
			}
			if err != nil || !res.Clean {
				t.Fatalf("update: %+v, %v", res, err)
			}
			wantFiles(t, s.Dir, map[string]string{"a.txt": "0\n", "b.txt": "b\n"})
		})
	}
}

// A running turn's update of a copy of several folders takes in every
// folder that moved, each under its name, and keeps the turn's own edits
// in both (his call, 2026-11-30: a person who added a second folder lost
// the update during a turn).
func TestUpdateInTurnTakesEveryFolder(t *testing.T) {
	one, two := t.TempDir(), t.TempDir()
	fixture(t, one, map[string]string{"a.txt": "line1\nline2\nline3\n"})
	fixture(t, two, map[string]string{"b.txt": "b1\nb2\nb3\n"})
	b, s := openPlacesT(t, []Place{{Name: "one", Folder: one, Ref: "fld_1"}, {Name: "two", Folder: two, Ref: "fld_2"}})
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}
	fixture(t, s.Dir, map[string]string{"one/a.txt": "OURS\nline2\nline3\n", "two/mine.txt": "mine\n"})
	fixture(t, one, map[string]string{"a.txt": "line1\nline2\nTHEIRS\n"})
	fixture(t, two, map[string]string{"b.txt": "b1\nb2\nTHEIRS\n", "new.txt": "new\n"})
	folders := func(ref string) (string, bool) {
		switch ref {
		case "fld_1":
			return one, true
		case "fld_2":
			return two, true
		}
		return "", false
	}
	res, err := b.UpdateInTurn(s, "", folders)
	if err != nil || !res.Clean || len(res.Unresolved) != 0 {
		t.Fatalf("update: %+v, %v", res, err)
	}
	wantFiles(t, s.Dir, map[string]string{
		"one/a.txt":    "OURS\nline2\nTHEIRS\n",
		"two/b.txt":    "b1\nb2\nTHEIRS\n",
		"two/new.txt":  "new\n",
		"two/mine.txt": "mine\n",
	})
}

// The merge base is the folder as the newest merge recorded in the copy
// read it, whatever a caller was told (review round 2026-11-30, P2): an
// update whose write stopped is finished by a later call that then meets a
// conflict and answers only that, so control still names the older base.
// The folder then undoes the change the stopped update read; the next
// update must take that undo in, not keep the old change as the session's.
func TestUpdateBaseIsTheNewestMergeInTheCopy(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "0\n", "c.txt": "c\n"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}
	fixture(t, s.Dir, map[string]string{"c.txt": "ours\n"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	fixture(t, src, map[string]string{"a.txt": "1\n"})
	stopWrite(t, func(string) error { return errors.New("stopped") })
	if _, err := b.UpdateInTurn(s, "", at(src)); err == nil {
		t.Fatal("the stopped write answered no error")
	}
	testStopWrite = nil
	// The next update finishes that one, then meets a conflict in c.txt and
	// changes nothing more: its answer does not say what it finished.
	fixture(t, src, map[string]string{"a.txt": "0\n", "c.txt": "theirs\n"})
	if res, err := b.UpdateFrom(s, "", at(src), false); err != nil || res.Clean {
		t.Fatalf("the conflicting update: %+v, %v", res, err)
	}
	wantFiles(t, s.Dir, map[string]string{"a.txt": "1\n", "c.txt": "ours\n"})
	// The person settles c.txt; the folder still holds a.txt at 0.
	fixture(t, src, map[string]string{"c.txt": "c\n"})
	res, err := b.UpdateFrom(s, "", at(src), true)
	if err != nil || !res.Clean {
		t.Fatalf("update: %+v, %v", res, err)
	}
	wantFiles(t, s.Dir, map[string]string{"a.txt": "0\n", "c.txt": "ours\n"})
}

// An update after an apply of a merge starts from the merge, which the
// folder holds since the apply (CodeRabbit and Fable, 2026-11-30: a base
// equal to the newest merge was taken for an older one and replaced by what
// the merge read, so the person's undo of a file the apply wrote was lost).
func TestUpdateAfterAnApplyOfTheMergeStartsFromIt(t *testing.T) {
	for _, inTurn := range []bool{false, true} {
		name := "between turns"
		if inTurn {
			name = "in a turn"
		}
		t.Run(name, func(t *testing.T) {
			src := t.TempDir()
			fixture(t, src, map[string]string{"a.txt": "0\n"})
			b, s := open(t, Copy, src)
			if !s.hasShadow() {
				t.Skip("the copy made no shadow repo on this disk")
			}
			fixture(t, s.Dir, map[string]string{"a.txt": "ours\n"})
			if _, err := b.Checkpoint(s, "t1"); err != nil {
				t.Fatal(err)
			}
			fixture(t, src, map[string]string{"b.txt": "b\n"})
			res, err := b.UpdateFrom(s, "", at(src), true)
			if err != nil || !res.Clean {
				t.Fatalf("update: %+v, %v", res, err)
			}
			// The apply writes the merge into the folder; the person then
			// sets a.txt back.
			fixture(t, src, map[string]string{"a.txt": "ours\n"})
			fixture(t, src, map[string]string{"a.txt": "0\n"})
			if inTurn {
				res, err = b.UpdateInTurn(s, res.Merged, at(src))
			} else {
				res, err = b.UpdateFrom(s, res.Merged, at(src), true)
			}
			if err != nil || !res.Clean {
				t.Fatalf("the update after the apply: %+v, %v", res, err)
			}
			wantFiles(t, s.Dir, map[string]string{"a.txt": "0\n", "b.txt": "b\n"})
		})
	}
}

// An update after an apply of a turn older than the newest merge starts from
// that turn (Fable's review, 2026-11-30, P2): the apply wrote the turn into the
// folder after the merge read it, so what the merge read no longer stands.
// Merging from it, the person's undo of a file the apply wrote was lost.
func TestUpdateAfterAnApplyOfAnOlderTurnStartsFromIt(t *testing.T) {
	for _, inTurn := range []bool{false, true} {
		name := "between turns"
		if inTurn {
			name = "in a turn"
		}
		t.Run(name, func(t *testing.T) {
			src := t.TempDir()
			fixture(t, src, map[string]string{"a.txt": "0\n"})
			b, s := open(t, Copy, src)
			if !s.hasShadow() {
				t.Skip("the copy made no shadow repo on this disk")
			}
			fixture(t, s.Dir, map[string]string{"a.txt": "ours\n"})
			if _, err := b.Checkpoint(s, "t1"); err != nil {
				t.Fatal(err)
			}
			fixture(t, s.Dir, map[string]string{"d.txt": "later\n"})
			if _, err := b.Checkpoint(s, "t2"); err != nil {
				t.Fatal(err)
			}
			fixture(t, src, map[string]string{"b.txt": "b\n"})
			if res, err := b.UpdateFrom(s, "", at(src), true); err != nil || !res.Clean {
				t.Fatalf("update: %+v, %v", res, err)
			}
			// The apply of t1 writes a.txt into the folder after the merge
			// read it; the person then sets a.txt back.
			fixture(t, src, map[string]string{"a.txt": "ours\n"})
			fixture(t, src, map[string]string{"a.txt": "0\n"})
			var res UpdateResult
			var err error
			if inTurn {
				res, err = b.UpdateInTurn(s, "t1", at(src))
			} else {
				res, err = b.UpdateFrom(s, "t1", at(src), true)
			}
			if err != nil || !res.Clean {
				t.Fatalf("the update after the apply: %+v, %v", res, err)
			}
			wantFiles(t, s.Dir, map[string]string{"a.txt": "0\n", "b.txt": "b\n", "d.txt": "later\n"})
		})
	}
}

// A newest merge made before merges kept their base, which control may never
// have heard of, still stands for the folder as it read it (CodeRabbit,
// 2026-11-30): taking control's older base kept the merge's a.txt as the
// session's own work after the folder set it back.
func TestUpdateAfterAnOlderMergeWithNoBaseStartsFromIt(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "0\n"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}
	fixture(t, s.Dir, map[string]string{"c.txt": "ours\n"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	fixture(t, src, map[string]string{"a.txt": "1\n"})
	res, err := b.UpdateFrom(s, "", at(src), true)
	if err != nil || !res.Clean {
		t.Fatalf("update: %+v, %v", res, err)
	}
	// Make its theirs as an older build did: the message keeps no base.
	ctx := context.Background()
	tree, err := s.shadowGit(ctx, "rev-parse", shadowRef(res.Theirs)+"^{tree}")
	if err != nil {
		t.Fatal(err)
	}
	parent, err := s.shadowGit(ctx, "rev-parse", shadowRef(res.Theirs)+"^")
	if err != nil {
		t.Fatal(err)
	}
	old, err := s.commitTree(ctx, strings.TrimSpace(string(tree)), "checkpoint theirs", strings.TrimSpace(string(parent)))
	if err != nil {
		t.Fatal(err)
	}
	// The merge as its parent, so it stays a checkpoint reachable from HEAD.
	mtree, err := s.shadowGit(ctx, "rev-parse", shadowRef(res.Merged)+"^{tree}")
	if err != nil {
		t.Fatal(err)
	}
	ours, err := s.shadowGit(ctx, "rev-parse", shadowRef(res.Merged)+"^1")
	if err != nil {
		t.Fatal(err)
	}
	merge, err := s.commitTree(ctx, strings.TrimSpace(string(mtree)), "checkpoint "+res.Merged, strings.TrimSpace(string(ours)), old)
	if err != nil {
		t.Fatal(err)
	}
	stdin := "update refs/heads/main " + merge + "\n" + "update " + shadowRef(res.Merged) + " " + merge + "\n" +
		"update " + shadowRef(res.Theirs) + " " + old + "\n"
	if err := s.shadowGitStdin(ctx, stdin, "update-ref", "--stdin"); err != nil {
		t.Fatal(err)
	}
	// Control never heard of that merge and still names the copy's base.
	fixture(t, src, map[string]string{"a.txt": "0\n"})
	res, err = b.UpdateFrom(s, "", at(src), true)
	if err != nil || !res.Clean {
		t.Fatalf("the next update: %+v, %v", res, err)
	}
	wantFiles(t, s.Dir, map[string]string{"a.txt": "0\n", "c.txt": "ours\n"})
}

// A machine whose only git is the tools bundle's runs every in-turn update
// with it (review round 2026-11-30, P2: two calls ran "git" from PATH, so
// every update failed there and the agent was told to call again).
func TestUpdateInTurnRunsOnlyTheNamedGit(t *testing.T) {
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	b, s, src := inTurnCopy(t)
	was := privateGitProgram.Load()
	UsePrivateGit(real, nil)
	t.Cleanup(func() { privateGitProgram.Store(was) })
	t.Setenv("PATH", t.TempDir())
	res, err := b.UpdateInTurn(s, "start", at(src))
	if err != nil || !res.Clean {
		t.Fatalf("update with no git on PATH: %+v, %v", res, err)
	}
	wantFiles(t, s.Dir, map[string]string{"a.txt": "OURS\nline2\nTHEIRS\n", "theirs.txt": "yours\n"})
}
