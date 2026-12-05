package workspace

import (
	"io/fs"
	"testing"
)

// A link is recorded with one mode whatever its machine gives links, so
// the same tree has the same id on Linux and macOS.
func TestLinkModeIsOneOnEveryMachine(t *testing.T) {
	h := TreeHash(LinkContent("a.txt"))
	linux := EncodeTree([]TreeEntry{{Name: "l", Hash: h, Mode: fs.ModeSymlink | 0o777, Size: 5}})
	mac := EncodeTree([]TreeEntry{{Name: "l", Hash: h, Mode: fs.ModeSymlink | 0o755, Size: 5}})
	if string(linux) != string(mac) {
		t.Fatalf("%q and %q", linux, mac)
	}
	if file := EncodeTree([]TreeEntry{{Name: "l", Hash: h, Mode: 0o755, Size: 5}}); string(file) == string(mac) {
		t.Fatal("a file and a link are one entry")
	}
}

// Between: a file only the earlier changeset changed goes back to the base;
// one changed again goes to its latest state; one put back is no step.
func TestBetween(t *testing.T) {
	f := func(h string) *File { return &File{Hash: h, Mode: 0o644} }
	from := &Changeset{Space: "s", Files: []FileChange{{Path: "a", Base: f("a0"), Now: f("a1")}, {Path: "b", Base: f("b0"), Now: f("b1")}}}
	to := &Changeset{Space: "s", Files: []FileChange{{Path: "b", Base: f("b0"), Now: f("b2")}, {Path: "c", Now: f("c1")}}}
	steps, err := Between(from, to)
	if err != nil || len(steps) != 3 || steps[0].To.Hash != "a0" || steps[1].From.Hash != "b1" || steps[1].To.Hash != "b2" || steps[2].From != nil {
		t.Fatalf("%+v %v", steps, err)
	}
	if _, err := Between(&Changeset{Space: "x"}, to); err != ErrNotComparable {
		t.Fatal("changesets of two copies compared")
	}
}

// A changeset that names a path through a .git, at any depth and in any case
// (one recorded before 0.6.11, or a backend's bug), gives no step: an apply
// never writes or removes a repository's own files.
func TestBetweenLeavesOutDotGit(t *testing.T) {
	f := func(h string) *File { return &File{Hash: h, Mode: 0o644} }
	to := &Changeset{Space: "s", Files: []FileChange{
		{Path: ".git/config", Now: f("c")},
		{Path: "lib/.git/hooks/pre-commit", Base: f("h0"), Now: f("h1")},
		{Path: "fresh/.GIT/HEAD", Now: f("x")},
		{Path: "sub/.git", Base: f("g")},
		{Path: "lib/a.go", Now: f("a")},
		{Path: "lib/.github/x", Now: f("y")},
	}}
	steps, err := Between(nil, to)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range steps {
		got = append(got, s.Path)
	}
	if len(got) != 2 || got[0] != "lib/.github/x" || got[1] != "lib/a.go" {
		t.Fatalf("steps: %v, want lib/.github/x and lib/a.go", got)
	}
}

// Overlay: the folder an update read (b2 changed in it, the person's own
// edit), after an apply went from the copy's base to a turn's changes (a1):
// it holds the person's b2 and the apply's a1. Applying the next turn from it
// writes only what that turn adds (#211).
func TestOverlay(t *testing.T) {
	f := func(h string) *File { return &File{Hash: h, Mode: 0o644} }
	read := &Changeset{Space: "s", Snapshot: "snap", BaseTaken: 7, Files: []FileChange{{Path: "b", Base: f("b0"), Now: f("b2")}}}
	t1 := &Changeset{Space: "s", Files: []FileChange{{Path: "a", Base: f("a0"), Now: f("a1")}}}
	t2 := &Changeset{Space: "s", Files: []FileChange{
		{Path: "a", Base: f("a0"), Now: f("a1")}, {Path: "b", Base: f("b0"), Now: f("b2")}, {Path: "d", Now: f("d1")}}}
	held, err := Overlay(read, nil, t1)
	if err != nil {
		t.Fatal(err)
	}
	if held.Space != "s" || held.Snapshot != "snap" || held.BaseTaken != 7 || held.Checkpoint != "" {
		t.Fatalf("header: %+v", held)
	}
	if len(held.Files) != 2 || held.Files[0].Path != "a" || held.Files[0].Now.Hash != "a1" || held.Files[0].Base.Hash != "a0" ||
		held.Files[1].Path != "b" || held.Files[1].Now.Hash != "b2" {
		t.Fatalf("files: %+v", held.Files)
	}
	steps, err := Between(held, t2)
	if err != nil || len(steps) != 1 || steps[0].Path != "d" {
		t.Fatalf("applying t2 from the overlay: %+v %v, want only d", steps, err)
	}
	// Without it, from what the update read alone, a would be written again.
	if steps, _ := Between(read, t2); len(steps) != 2 || steps[0].Path != "a" {
		t.Fatalf("applying t2 from the read alone: %+v", steps)
	}
}

// Overlay: a file an apply put back as the copy's base had it is no longer
// listed, one it removed is listed as removed, and the inputs stay as they were.
func TestOverlayPutBackAndRemoved(t *testing.T) {
	f := func(h string) *File { return &File{Hash: h, Mode: 0o644} }
	base := &Changeset{Space: "s", Files: []FileChange{{Path: "a", Base: f("a0"), Now: f("a1")}, {Path: "r", Base: f("r0"), Now: f("r1")}}}
	from := &Changeset{Space: "s", Files: []FileChange{{Path: "a", Base: f("a0"), Now: f("a1")}}}
	to := &Changeset{Space: "s", Files: []FileChange{{Path: "r", Base: f("r0")}}} // r removed, a back to a0
	held, err := Overlay(base, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(held.Files) != 1 || held.Files[0].Path != "r" || held.Files[0].Now != nil {
		t.Fatalf("files: %+v, want only r, removed", held.Files)
	}
	if len(base.Files) != 2 || base.Files[0].Now.Hash != "a1" {
		t.Fatalf("base changed: %+v", base.Files)
	}
	if _, err := Overlay(base, from, nil); err != ErrNotComparable {
		t.Fatalf("a nil to: %v, want ErrNotComparable", err)
	}
	if _, err := Overlay(base, &Changeset{Space: "other"}, to); err != ErrNotComparable {
		t.Fatalf("a from of another copy: %v, want ErrNotComparable", err)
	}
	if _, err := Overlay(base, from, &Changeset{Space: "other"}); err != ErrNotComparable {
		t.Fatalf("changesets of two copies: %v", err)
	}
	if held, err := Overlay(nil, nil, to); err != nil || len(held.Files) != 1 || held.Space != "s" {
		t.Fatalf("a nil base: %+v %v", held, err)
	}
	if held, _ := Overlay(base, from, &Changeset{Space: "s", Truncated: true}); !held.Truncated {
		t.Fatal("a truncated changeset gave a whole one")
	}
}
