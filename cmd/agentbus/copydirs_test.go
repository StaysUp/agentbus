package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/wall"
)

// New copies go beside the data folder, never in it, so a Copy turn's wall
// denies the data folder whole; the folders earlier builds made copies in
// are still read, so an open copy is found where it is and never moved.
func TestCopyDirsBesideTheDataFolder(t *testing.T) {
	t.Parallel()
	home := filepath.Join(t.TempDir(), "agentbus")
	workdir, old := copyDirs(home + "/")
	if workdir != home+"-copies" {
		t.Fatalf("new copies go to %s, want %s-copies", workdir, home)
	}
	if strings.HasPrefix(workdir, home+"/") {
		t.Fatalf("new copies %s are inside the data folder %s", workdir, home)
	}
	want := []string{filepath.Join(home, "sessions"), filepath.Join(home, "worktrees")}
	if len(old) != 2 || old[0] != want[0] || old[1] != want[1] {
		t.Fatalf("older copy folders %q, want %q", old, want)
	}
}

// The lists of home_files earlier builds kept beside each home, in the data
// folder or in the copies folder, are removed unread, never taken in: a turn
// could write there, a link to the data folder's token or a list naming
// another session's files (found in review 2026-12-01). Each home's record
// is made new and empty, also by a start that runs again after one that
// stopped: what is at a record's place is never kept.
func TestTurnFoldersStartGrantsFresh(t *testing.T) {
	t.Parallel()
	home := filepath.Join(t.TempDir(), "agentbus")
	old, made, homes := filepath.Join(home, "homes"), filepath.Join(home, homesMadeDir), homesOf(home)
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	token := filepath.Join(home, "token")
	write(token, "secret\n")
	for _, s := range []string{"s_a", "s_b"} {
		write(filepath.Join(old, s, ".gitconfig"), "[user]\n")
	}
	write(filepath.Join(old, "s_a.grants"), ".gitconfig")
	if err := os.Symlink(token, filepath.Join(old, "s_b.grants")); err != nil {
		t.Fatal(err)
	}
	// A start that stops before the homes move (one is in the way), then
	// one that runs again: the record is made new, not kept.
	write(filepath.Join(homes, "s_b"), "in the way")
	if err := os.WriteFile(filepath.Join(home, turnFoldersMade), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := turnFolders(home, func(string, ...any) {}); err == nil {
		t.Fatal("a home in the way did not stop the start")
	}
	write(filepath.Join(made, "s_b"), ".gitconfig")
	if err := os.Remove(filepath.Join(homes, "s_b")); err != nil {
		t.Fatal(err)
	}
	// A build that kept lists beside the homes in the copies folder.
	if err := os.Symlink(token, filepath.Join(homes, "s_c.grants")); err != nil {
		t.Fatal(err)
	}
	if _, err := turnFolders(home, func(string, ...any) {}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"s_a", "s_b"} {
		if b, err := os.ReadFile(filepath.Join(made, s)); err != nil || len(b) != 0 {
			t.Errorf("%s's record: %q %v, want it empty", s, b, err)
		}
	}
	entries, _ := os.ReadDir(homes)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".grants") {
			t.Errorf("%s is still beside the homes", e.Name())
		}
	}
	if b, err := os.ReadFile(token); err != nil || string(b) != "secret\n" {
		t.Fatalf("the token: %q %v", b, err)
	}
}

// A turn of a released build could make names in the data folder, so
// homes-made, and a session's record in it, may be there before this
// build's first start: a link to the token, a file listing files for the
// runner to remove, or homes-made itself a link (found in review
// 2026-12-01). The first start sets homes-made aside, follows no link in
// it, and makes each moved home's record new and empty.
func TestTurnFoldersPlantedRecords(t *testing.T) {
	t.Parallel()
	quiet := func(string, ...any) {}
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	setup := func() (home, token, made string) {
		home = filepath.Join(t.TempDir(), "agentbus")
		token, made = filepath.Join(home, "token"), filepath.Join(home, homesMadeDir)
		write(token, "secret\n")
		for _, s := range []string{"s_a", "s_b"} {
			write(filepath.Join(home, "homes", s, ".gitconfig"), "[user]\n")
		}
		return home, token, made
	}
	check := func(home, token, made string) {
		t.Helper()
		if _, err := turnFolders(home, quiet); err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{"s_a", "s_b"} {
			fi, err := os.Lstat(filepath.Join(made, s))
			if err != nil || !fi.Mode().IsRegular() || fi.Size() != 0 {
				t.Errorf("%s's record is not a new, empty file: %v %v", s, fi, err)
			}
		}
		if fi, err := os.Lstat(made); err != nil || !fi.IsDir() {
			t.Errorf("homes-made is not a folder of its own: %v", err)
		}
		if n, _ := os.ReadDir(made); len(n) != 2 {
			t.Errorf("homes-made holds %d names, want the two records", len(n))
		}
		if b, err := os.ReadFile(token); err != nil || string(b) != "secret\n" {
			t.Fatalf("the token: %q %v", b, err)
		}
	}

	// A link to the token and a list of files, at two sessions' records,
	// and a record for a session with no home.
	home, token, made := setup()
	if err := os.MkdirAll(made, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(token, filepath.Join(made, "s_a")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(made, "s_b"), ".gitconfig")
	write(filepath.Join(made, "s_x"), "")
	check(home, token, made)

	// homes-made itself a link to a folder of the person's.
	home, token, made = setup()
	theirs := t.TempDir()
	if err := os.Symlink(theirs, made); err != nil {
		t.Fatal(err)
	}
	check(home, token, made)
	if n, _ := os.ReadDir(theirs); len(n) != 0 {
		t.Fatalf("records were written through the link: %d", len(n))
	}
}

// The folders a turn uses beside the copies, its home and the API client's
// folder, are made at start, and the homes an earlier build kept in the data
// folder move in: the wall hides the data folder whole (found in review
// 2026-11-30). A turn of an earlier build could have made either: on this
// build's first start whatever is at either name is set aside, whatever its
// modes. A later start, or one after a first one that stopped, never sets
// aside a home, nor the client's folder a running turn's wall denies.
func TestTurnFolders(t *testing.T) {
	t.Parallel()
	quiet := func(string, ...any) {}
	mk := func(p string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	put := func(p string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("kept"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	kept := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	names := func(dir string) []string {
		var out []string
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			out = append(out, e.Name())
		}
		return out
	}
	newHome := func() string {
		home := filepath.Join(t.TempDir(), "agentbus")
		put(filepath.Join(home, "token"))
		return home
	}

	// A first start: what a turn of an earlier build planted at both names
	// is set aside and removed, read-only or unreadable as it may be, and
	// the old homes move in.
	home := newHome()
	homes, bin := homesOf(home), apiDirOf(home)
	put(filepath.Join(home, "homes", "s_a", ".gitconfig"))
	put(filepath.Join(bin, "git"))
	mk(filepath.Join(bin, "agentbus-api"), 0o700)
	mk(bin, 0o300)
	theirs := t.TempDir()
	put(filepath.Join(homes, "s_b", ".bashrc"))
	if err := os.Symlink(theirs, filepath.Join(homes, "s_b", ".claude")); err != nil {
		t.Fatal(err)
	}
	put(filepath.Join(homes, "s_b.grants"))
	put(filepath.Join(homes, "s_a", ".gitconfig"))
	put(filepath.Join(homes, "locked", "f"))
	mk(filepath.Join(homes, "locked"), 0o500)
	mk(homes, 0o300)
	if got, err := turnFolders(home, quiet); err != nil || got != homes {
		t.Fatalf("first start: %q %v", got, err)
	}
	if n := names(bin); len(n) != 0 {
		t.Fatalf("the client's folder holds %v, want nothing planted", n)
	}
	if n := names(homes); len(n) != 1 || n[0] != "s_a" || kept(filepath.Join(home, "homes")) {
		t.Fatalf("the homes folder holds %v, want the moved home s_a alone", n)
	}
	if n := names(filepath.Join(home, homesMadeDir)); len(n) != 1 || n[0] != "s_a" {
		t.Fatalf("homes recorded %v, want the moved home s_a", n)
	}
	if n := names(home + copiesSuffix); len(n) != 2 {
		t.Fatalf("the copies folder holds %v, want what was set aside removed", n)
	}
	if n := names(theirs); len(n) != 0 {
		t.Fatalf("something was written through a planted link: %v", n)
	}

	// A later start keeps both folders as they are (nothing reads the old
	// client's folder since 0.6.12).
	put(filepath.Join(bin, "git"))
	if _, err := turnFolders(home, quiet); err != nil || !kept(filepath.Join(homes, "s_a", ".gitconfig")) || !kept(filepath.Join(bin, "git")) {
		t.Fatalf("a later start: %v, homes %v, client's folder %v", err, names(homes), names(bin))
	}

	// A link in the homes' place is set aside, never followed.
	home = newHome()
	if err := os.MkdirAll(home+copiesSuffix, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(theirs, homesOf(home)); err != nil {
		t.Fatal(err)
	}
	if _, err := turnFolders(home, quiet); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{homesOf(home), apiDirOf(home)} {
		if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
			t.Fatalf("%s is not a folder of its own: %v", dir, err)
		}
	}
	if n := names(theirs); len(n) != 0 {
		t.Fatalf("something was written through the link: %v", n)
	}

	// Old homes beside homes already there (a later build run again after
	// an earlier one) move in; a home in both places is never replaced.
	put(filepath.Join(home, "homes", "s_c", ".gitconfig"))
	if _, err := turnFolders(home, quiet); err != nil || !kept(filepath.Join(homesOf(home), "s_c", ".gitconfig")) {
		t.Fatalf("old homes did not move in beside the others: %v", err)
	}
	put(filepath.Join(home, "homes", "s_c", ".gitconfig"))
	if _, err := turnFolders(home, quiet); err == nil || !strings.Contains(err.Error(), filepath.Join(home, "homes")) {
		t.Fatalf("a home in both places: %v, want an error naming the old homes", err)
	}

	// The rest needs folders the test cannot write or list: root writes and
	// lists one whatever its mode.
	if os.Geteuid() == 0 {
		t.Skip("root writes and lists a folder whatever its mode")
	}

	// Homes that cannot move stop a first start, and no new homes are made.
	// Moved by hand, as the error says, the next start keeps them.
	home = newHome()
	put(filepath.Join(home, "homes", "s_a", "transcript.jsonl"))
	if err := os.Chmod(filepath.Join(home, "homes"), 0o500); err != nil {
		t.Fatal(err)
	}
	_, err := turnFolders(home, quiet)
	os.Chmod(filepath.Join(home, "homes"), 0o700)
	if err == nil || !strings.Contains(err.Error(), filepath.Join(home, "homes")) || kept(homesOf(home)) {
		t.Fatalf("homes that cannot move: %v, want an error naming them and no new homes", err)
	}
	if err := os.Rename(filepath.Join(home, "homes"), homesOf(home)); err != nil {
		t.Fatal(err)
	}
	if _, err := turnFolders(home, quiet); err != nil || !kept(filepath.Join(homesOf(home), "s_a", "transcript.jsonl")) {
		t.Fatalf("homes moved by hand were lost on the next start: %v", err)
	}

	// A marker that cannot be written stops the start before a home moves.
	home = newHome()
	put(filepath.Join(home, "homes", "s_a", "transcript.jsonl"))
	if err := os.Chmod(home, 0o500); err != nil {
		t.Fatal(err)
	}
	_, err = turnFolders(home, quiet)
	os.Chmod(home, 0o700)
	if err == nil || !strings.Contains(err.Error(), "turn-folders") || !kept(filepath.Join(home, "homes", "s_a", "transcript.jsonl")) || kept(homesOf(home)) {
		t.Fatalf("a marker that cannot be written: %v, want the start stopped with the homes where they were", err)
	}

	// A copies folder a turn made unsearchable stops the first start before
	// the marker, and the next one, with its mode fixed, sets the plant aside.
	home = newHome()
	put(filepath.Join(homesOf(home), "s_b", ".zshenv"))
	if err := os.Chmod(home+copiesSuffix, 0); err != nil {
		t.Fatal(err)
	}
	_, err = turnFolders(home, quiet)
	os.Chmod(home+copiesSuffix, 0o700)
	if err == nil || kept(filepath.Join(home, turnFoldersMade)) {
		t.Fatalf("an unsearchable copies folder: %v, want the start stopped before the marker", err)
	}
	if _, err := turnFolders(home, quiet); err != nil || kept(filepath.Join(homesOf(home), "s_b")) {
		t.Fatalf("the next start: %v, homes %v, want the planted home set aside", err, names(homesOf(home)))
	}
}

// A copy the settings upgrade of an earlier build made beside the data
// folder, whole or .partial, is moved into it: it holds the token, and a Copy
// turn's wall hides the data folder whole, never what is beside it (found in
// review 2026-11-30). Other folders beside it stay. A turn can write beside
// it: a folder it plants read-only, or under a name taken inside, is moved
// all the same, and a link is left, so none of them stops the start.
func TestMoveCopiesIn(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	home := filepath.Join(parent, "agentbus")
	put := func(p string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("owner-token"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(home, "token"))
	moved := []string{"agentbus-2026-11-12-before-settings-db", "agentbus-2026-11-13-before-settings-db.partial", "agentbus-2026-11-14-before-settings-db"}
	others := []string{"agentbus-copies", "agentbus-notes-before-settings-db", "other-2026-11-12-before-settings-db"}
	for _, name := range append(append([]string{}, moved...), others...) {
		put(filepath.Join(parent, name, "token"))
	}
	if err := os.Chmod(filepath.Join(parent, moved[2]), 0o500); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(parent, "agentbus-2026-11-15-before-settings-db")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	if err := moveCopiesIn(home); err != nil {
		t.Fatal(err)
	}
	for _, name := range moved {
		if _, err := os.Stat(filepath.Join(home, name, "token")); err != nil {
			t.Errorf("%s was not moved in: %v", name, err)
		}
		if _, err := os.Lstat(filepath.Join(parent, name)); !os.IsNotExist(err) {
			t.Errorf("%s is still beside the data folder: %v", name, err)
		}
	}
	for _, name := range others {
		if _, err := os.Stat(filepath.Join(parent, name, "token")); err != nil {
			t.Errorf("%s was moved: %v", name, err)
		}
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was moved: %v", err)
	}
	// A parent that cannot be listed stops the start: a copy in it could not
	// be ruled out. Root lists a folder whatever its mode.
	if os.Geteuid() != 0 {
		if err := os.Chmod(parent, 0o300); err != nil {
			t.Fatal(err)
		}
		err := moveCopiesIn(home)
		os.Chmod(parent, 0o700)
		if err == nil || !strings.Contains(err.Error(), parent) {
			t.Fatalf("a parent that cannot be listed: %v, want an error naming it", err)
		}
	}
	// A name taken inside, as a turn can plant one again beside it, moves to a
	// free name and never stops the start.
	put(filepath.Join(parent, moved[0], "token"))
	if err := moveCopiesIn(home); err != nil {
		t.Fatalf("a copy whose name is taken inside stopped the start: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, moved[0]+".2", "token")); err != nil {
		t.Fatalf("it was not moved in under a free name: %v", err)
	}
}

// A wall refusal keeps only fixed wording, even for a wrapped error.
func TestWallErrorNamesACopyInTheDataFolder(t *testing.T) {
	t.Parallel()
	if got := wallError(fmt.Errorf("built: %w", wall.ErrInData)).Error(); !strings.Contains(got, "close the session and start a new one") {
		t.Errorf("a copy in the data folder: %q", got)
	}
	if got := wallError(fmt.Errorf("private folder: %w", wall.ErrPattern)); got != wall.ErrPattern {
		t.Errorf("a path srt reads as a pattern: %v", got)
	}
	if got := wallError(errors.New("anything")).Error(); got != "its settings could not be written" {
		t.Errorf("another refusal: %q", got)
	}
}
