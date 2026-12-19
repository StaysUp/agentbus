package isolation

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// diffNames are the paths that changed between two checkpoints of a git-backed
// copy, sorted.
func diffNames(t *testing.T, b Backend, s *Space, from, to string) []string {
	t.Helper()
	c, err := b.Diff(s, from, to)
	if err != nil {
		t.Fatalf("diff %s..%s: %v", from, to, err)
	}
	var out []string
	for _, ch := range c.Files {
		out = append(out, ch.Path)
	}
	sort.Strings(out)
	return out
}

func changesetNames(t *testing.T, s *Space, name string) []string {
	t.Helper()
	m := changeset(t, s, name)
	out := make([]string, 0, len(m))
	for p := range m {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// A clean update brings the folder's changes into the copy next to the
// session's own, records theirs and the merge as checkpoints, and -- the point
// of the feature -- leaves theirs..merged holding only the session's work, so a
// later apply writes just that against the folder as it is now.
func TestUpdateCleanMerge(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "line1\nline2\nline3\n", "keep.txt": "k\n"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}

	// The session's work in the copy: change line1 of a.txt, add ours.txt.
	fixture(t, s.Dir, map[string]string{"a.txt": "OURS\nline2\nline3\n", "ours.txt": "mine\n"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}

	// The folder moved on (another session applied, or the person edited):
	// change line3 of a.txt, add theirs.txt, and an ignored dependency folder.
	fixture(t, src, map[string]string{"a.txt": "line1\nline2\nTHEIRS\n", "theirs.txt": "yours\n", "node_modules/pkg.txt": "junk\n"})

	res, err := b.UpdateFrom(s, "", at(src), false)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if !res.Clean {
		t.Fatalf("update was not clean: conflicts %v", res.Conflicts)
	}
	if res.Theirs == "" || res.Merged == "" {
		t.Fatalf("update recorded no checkpoints: %+v", res)
	}

	// The copy now holds both sides' work and the ignored folder is NOT merged.
	if got := read(t, filepath.Join(s.Dir, "a.txt")); got != "OURS\nline2\nTHEIRS\n" {
		t.Fatalf("a.txt did not three-way merge: %q", got)
	}
	if read(t, filepath.Join(s.Dir, "ours.txt")) != "mine\n" {
		t.Fatal("the session's own new file was lost by the update")
	}
	if read(t, filepath.Join(s.Dir, "theirs.txt")) != "yours\n" {
		t.Fatal("the folder's new file did not reach the copy")
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "node_modules", "pkg.txt")); !os.IsNotExist(err) {
		t.Fatal("an ignored dependency folder was merged into the copy")
	}

	// The baseline the folder matches (theirs) carries the folder's changes;
	// theirs..merged is exactly the session's own work.
	if got, want := changesetNames(t, s, res.Theirs), []string{"a.txt", "theirs.txt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("theirs changeset = %v, want %v", got, want)
	}
	if got, want := diffNames(t, b, s, res.Theirs, res.Merged), []string{"a.txt", "ours.txt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("theirs..merged = %v, want the session's work %v", got, want)
	}
}

// A real conflict (the same lines changed on both sides) changes nothing in the
// copy and names the files, so the person can ask the agent to resolve it.
func TestUpdateConflictChangesNothing(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "line1\nline2\n", "keep.txt": "k\n"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}

	fixture(t, s.Dir, map[string]string{"a.txt": "OURS\nline2\n", "ours.txt": "mine\n"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	// The folder changed the same line a different way.
	fixture(t, src, map[string]string{"a.txt": "THEIRS\nline2\n"})

	res, err := b.UpdateFrom(s, "", at(src), false)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if res.Clean {
		t.Fatal("a conflicting update reported clean")
	}
	if !reflect.DeepEqual(res.Conflicts, []string{"a.txt"}) {
		t.Fatalf("conflicts = %v, want [a.txt]", res.Conflicts)
	}
	if res.Merged != "" || res.Theirs != "" {
		t.Fatalf("a conflict recorded checkpoints: %+v", res)
	}
	// The copy is exactly as it was: the session's work intact, no theirs file.
	if got := read(t, filepath.Join(s.Dir, "a.txt")); got != "OURS\nline2\n" {
		t.Fatalf("the copy changed on a conflict: a.txt = %q", got)
	}
	if read(t, filepath.Join(s.Dir, "ours.txt")) != "mine\n" {
		t.Fatal("the session's work was disturbed by a conflicting update")
	}
	// Only Base and t1 remain: no update checkpoints were recorded.
	for _, n := range names(t, b, s) {
		if n != Base && n != "t1" {
			t.Fatalf("a conflict left checkpoint %q", n)
		}
	}
}

// Regression (Codex P2.5): an update must not revert a permission bit the folder
// changed and the session did not. Base keep.txt is 0600; the person relaxes the
// folder's copy to 0644; a clean update keeps 0644, not the session side's 0600.
func TestUpdateKeepsFolderOnlyModeChange(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "one\n", "keep.txt": "k\n"})
	if err := os.Chmod(filepath.Join(src, "keep.txt"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}
	// The session edits a.txt (its own work), not keep.txt's mode.
	fixture(t, s.Dir, map[string]string{"a.txt": "one\nwork\n"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	// The person relaxes keep.txt in the folder to 0644.
	if err := os.Chmod(filepath.Join(src, "keep.txt"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := b.UpdateFrom(s, "", at(src), false)
	if err != nil || !res.Clean {
		t.Fatalf("update: clean=%v conflicts=%v err=%v", res.Clean, res.Conflicts, err)
	}
	fi, err := os.Lstat(filepath.Join(s.Dir, "keep.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Fatalf("keep.txt mode after update = %o, want 0644 (the folder's change kept, not reverted to 0600)", fi.Mode().Perm())
	}
}

// A rename is identity, not a new path: if the session renames a file and
// the folder makes that file restrictive, the update carries the restrictive
// mode to the renamed path.
func TestUpdateKeepsFolderModeAcrossSessionRename(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"secret.txt": "secret\n"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}
	if err := os.Rename(filepath.Join(s.Dir, "secret.txt"), filepath.Join(s.Dir, "private.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(src, "secret.txt"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := b.UpdateFrom(s, "", at(src), false)
	if err != nil || !res.Clean {
		t.Fatalf("update: clean=%v conflicts=%v err=%v", res.Clean, res.Conflicts, err)
	}
	fi, err := os.Lstat(filepath.Join(s.Dir, "private.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("private.txt mode after update = %o, want 0600", fi.Mode().Perm())
	}
}

// The inverse rename case: the folder renames the file while the session
// makes it restrictive, so the session's mode follows identity to the new path.
func TestUpdateKeepsSessionModeAcrossFolderRename(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"secret.txt": "secret\n"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}
	if err := os.Chmod(filepath.Join(s.Dir, "secret.txt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(src, "secret.txt"), filepath.Join(src, "private.txt")); err != nil {
		t.Fatal(err)
	}
	res, err := b.UpdateFrom(s, "", at(src), false)
	if err != nil || !res.Clean {
		t.Fatalf("update: clean=%v conflicts=%v err=%v", res.Clean, res.Conflicts, err)
	}
	fi, err := os.Lstat(filepath.Join(s.Dir, "private.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("private.txt mode after update = %o, want 0600", fi.Mode().Perm())
	}
}

// Regression (Codex P1.3): a clean update reports the pre-update head, and
// restoring to it undoes the merge, so a caller whose publish fails can leave the
// copy matching control's unchanged view.
func TestUpdatePriorHeadUndoesTheMerge(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "one\n"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}
	fixture(t, s.Dir, map[string]string{"a.txt": "one\nwork\n", "ours.txt": "mine\n"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	fixture(t, src, map[string]string{"theirs.txt": "yours\n"})
	res, err := b.UpdateFrom(s, "", at(src), false)
	if err != nil || !res.Clean {
		t.Fatalf("update: clean=%v err=%v", res.Clean, err)
	}
	if res.PriorHead != "t1" {
		t.Fatalf("prior head = %q, want t1", res.PriorHead)
	}
	// The merge brought theirs.txt into the copy.
	if _, err := os.Stat(filepath.Join(s.Dir, "theirs.txt")); err != nil {
		t.Fatal("the merge did not bring theirs.txt into the copy")
	}
	// Undo: restore to the pre-update head drops the merge, keeps the session's work.
	// Rollback is not staged Discard: a merge that control cannot record must
	// still be undone when an unreadable new file cannot be backed up.
	fixture(t, s.Dir, map[string]string{"unrecorded-merge.tmp": "temporary merge work"})
	if err := os.Chmod(filepath.Join(s.Dir, "unrecorded-merge.tmp"), 0); err != nil {
		t.Fatal(err)
	}
	if err := b.RollbackUpdate(s, res.PriorHead); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "unrecorded-merge.tmp")); !os.IsNotExist(err) {
		t.Fatal("rollback did not clean the temporary merge work")
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "theirs.txt")); !os.IsNotExist(err) {
		t.Fatal("restoring the prior head did not undo the merge (theirs.txt remains)")
	}
	if read(t, filepath.Join(s.Dir, "ours.txt")) != "mine\n" || read(t, filepath.Join(s.Dir, "a.txt")) != "one\nwork\n" {
		t.Fatal("restoring the prior head disturbed the session's own work")
	}
}

// Regression (Codex r2 finding 3): a file the base tracked that the folder later
// adds to .gitignore -- while keeping the file -- must not vanish from the copy.
// theirs is seeded from the merge-base tree, so git keeps the still-present
// tracked file rather than treating a new ignore rule as a deletion.
func TestUpdateKeepsNewlyIgnoredTrackedFile(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "one\n", "keep.txt": "k\n"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}
	fixture(t, s.Dir, map[string]string{"a.txt": "one\nwork\n"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	// The person adds keep.txt to .gitignore in the folder but keeps the file.
	fixture(t, src, map[string]string{".gitignore": "keep.txt\n"})
	res, err := b.UpdateFrom(s, "", at(src), false)
	if err != nil || !res.Clean {
		t.Fatalf("update: clean=%v conflicts=%v err=%v", res.Clean, res.Conflicts, err)
	}
	if read(t, filepath.Join(s.Dir, "keep.txt")) != "k\n" {
		t.Fatalf("keep.txt was removed from the copy by a new ignore rule, want it kept")
	}
}

// A merge (UpdateFrom with merge) that meets a conflict does not stop: the
// conflicting file enters the copy with both sides between conflict markers,
// the clean parts merge as usual, the folder baseline moves to theirs, and the
// file is named Unresolved. The folder is only read.
func TestUpdateMergeLeavesMarkers(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "line1\nline2\n", "b.txt": "b1\nb2\nb3\n"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}
	fixture(t, s.Dir, map[string]string{"a.txt": "OURS\nline2\n", "b.txt": "OURS\nb2\nb3\n", "ours.txt": "mine\n"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	fixture(t, src, map[string]string{"a.txt": "THEIRS\nline2\n", "b.txt": "b1\nb2\nTHEIRS\n", "theirs.txt": "yours\n"})
	before := read(t, filepath.Join(src, "a.txt"))

	res, err := b.UpdateFrom(s, "", at(src), true)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if !res.Clean || res.Theirs == "" || res.Merged == "" {
		t.Fatalf("a merge did not record the merge: %+v", res)
	}
	if !reflect.DeepEqual(res.Unresolved, []string{"a.txt"}) || len(res.Conflicts) != 0 {
		t.Fatalf("unresolved = %v conflicts = %v, want unresolved [a.txt]", res.Unresolved, res.Conflicts)
	}
	got := read(t, filepath.Join(s.Dir, "a.txt"))
	for _, want := range []string{"<<<<<<< ", "OURS\n", "=======\n", "THEIRS\n", ">>>>>>> "} {
		if !strings.Contains(got, want) {
			t.Fatalf("a.txt holds no %q: %q", want, got)
		}
	}
	if got := read(t, filepath.Join(s.Dir, "b.txt")); got != "OURS\nb2\nTHEIRS\n" {
		t.Fatalf("b.txt did not merge cleanly beside the conflict: %q", got)
	}
	if read(t, filepath.Join(s.Dir, "theirs.txt")) != "yours\n" || read(t, filepath.Join(s.Dir, "ours.txt")) != "mine\n" {
		t.Fatal("a side's new file was lost by the merge")
	}
	// The baseline moved: theirs..merged is the session's work (with a.txt as
	// the agent must still resolve it), not the folder's changes.
	if got, want := diffNames(t, b, s, res.Theirs, res.Merged), []string{"a.txt", "b.txt", "ours.txt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("theirs..merged = %v, want %v", got, want)
	}
	if read(t, filepath.Join(src, "a.txt")) != before {
		t.Fatal("the merge wrote the person's folder")
	}
	if _, err := os.Stat(filepath.Join(src, ".git")); !os.IsNotExist(err) {
		t.Fatal("the merge made a .git in the person's folder")
	}
}

// A merge with no conflict behaves exactly as an update: nothing unresolved.
func TestUpdateMergeCleanIsUpdate(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "line1\nline2\nline3\n"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}
	fixture(t, s.Dir, map[string]string{"a.txt": "OURS\nline2\nline3\n"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	fixture(t, src, map[string]string{"a.txt": "line1\nline2\nTHEIRS\n"})
	res, err := b.UpdateFrom(s, "", at(src), true)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if !res.Clean || len(res.Unresolved) != 0 {
		t.Fatalf("a clean merge = %+v, want clean with nothing unresolved", res)
	}
	if got := read(t, filepath.Join(s.Dir, "a.txt")); got != "OURS\nline2\nTHEIRS\n" {
		t.Fatalf("a.txt = %q", got)
	}
}

// A conflict markers cannot show -- a binary file, or one side removed the
// file the other changed -- makes a merge change nothing and names it, so no
// side's change is lost silently (review finding, 2026-11-24).
func TestUpdateMergeRefusesUnmergeable(t *testing.T) {
	for name, folderSide := range map[string]func(t *testing.T, src string){
		"binary": func(t *testing.T, src string) {
			if err := os.WriteFile(filepath.Join(src, "a.bin"), []byte("THEIRS\x00\x01"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"removed": func(t *testing.T, src string) {
			if err := os.Remove(filepath.Join(src, "a.bin")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			src := t.TempDir()
			fixture(t, src, map[string]string{"a.bin": "base\x00\x01", "t.txt": "x\n"})
			b, s := open(t, Copy, src)
			if !s.hasShadow() {
				t.Skip("the copy made no shadow repo on this disk")
			}
			fixture(t, s.Dir, map[string]string{"a.bin": "OURS\x00\x01"})
			if _, err := b.Checkpoint(s, "t1"); err != nil {
				t.Fatal(err)
			}
			folderSide(t, src)
			res, err := b.UpdateFrom(s, "", at(src), true)
			if err != nil {
				t.Fatalf("merge: %v", err)
			}
			if res.Clean || !reflect.DeepEqual(res.Unmergeable, []string{"a.bin"}) || res.Merged != "" {
				t.Fatalf("merge = %+v, want nothing changed with a.bin unmergeable", res)
			}
			if got := read(t, filepath.Join(s.Dir, "a.bin")); got != "OURS\x00\x01" {
				t.Fatalf("the copy changed: %q", got)
			}
		})
	}
}

// A text conflict in a file whose mode the person changed keeps the person's
// mode in the merge: the side that changed it from the base wins (review
// finding, 2026-11-24: the session's mode always won and Apply undid chmod +x).
func TestUpdateMergeKeepsFolderMode(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"run.sh": "echo one\n"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("the copy made no shadow repo on this disk")
	}
	fixture(t, s.Dir, map[string]string{"run.sh": "echo OURS\n"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	fixture(t, src, map[string]string{"run.sh": "echo THEIRS\n"})
	if err := os.Chmod(filepath.Join(src, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := b.UpdateFrom(s, "", at(src), true)
	if err != nil || !res.Clean || len(res.Unresolved) != 1 {
		t.Fatalf("merge: %+v %v", res, err)
	}
	fi, err := os.Stat(filepath.Join(s.Dir, "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("run.sh mode = %v, want the folder's executable bit kept", fi.Mode().Perm())
	}
	if diff := diffNames(t, b, s, res.Theirs, res.Merged); !reflect.DeepEqual(diff, []string{"run.sh"}) {
		t.Fatalf("theirs..merged = %v", diff)
	}
}

func TestRegularMode(t *testing.T) {
	for m, want := range map[string]bool{"100644": true, "100755": true, "": false, "120000": false, "160000": false} {
		if regularMode(m) != want {
			t.Errorf("regularMode(%q) = %v, want %v", m, !want, want)
		}
	}
}

// at finds every folder reference at path: a copy of one folder.
func at(path string) FolderPaths {
	return func(string) (string, bool) { return path, true }
}
