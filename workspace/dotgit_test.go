package workspace

import "testing"

// c is the character with code point r, kept as a number so the test file
// holds no invisible character.
func c(r rune) string { return string(r) }

// A name a disk may read as .git is .git: any case, and with the characters
// HFS+ ignores in a name. A name that only looks close is not.
func TestIsDotGitReadsNamesAsTheDiskDoes(t *testing.T) {
	for _, name := range []string{
		".git", ".GIT", ".Git", ".gIt",
		".g" + c(0x200c) + "it", c(0x200d) + ".git", ".git" + c(0x200e), ".gi" + c(0x200f) + "t",
		"." + c(0x202a) + "g" + c(0x202b) + "i" + c(0x202c) + "t" + c(0x202d), c(0x202e) + ".git",
		".g" + c(0x206a) + "it" + c(0x206f), c(0xfeff) + ".GIT",
	} {
		if !IsDotGit(name) {
			t.Errorf("IsDotGit(%+q) = false, want true", name)
		}
	}
	for _, name := range []string{
		"", ".gi", ".gitx", "git", "..git", ".g it", ".g" + c(0xe9) + "t", ".g" + c(0x131) + "t",
		".gitmodules", c(0x200b) + ".git",
	} {
		if IsDotGit(name) {
			t.Errorf("IsDotGit(%+q) = true, want false", name)
		}
	}
}

// An apply never writes a path through a .git, however the name is spelled.
func TestBetweenLeavesOutEverySpellingOfDotGit(t *testing.T) {
	f := &File{Hash: "h", Mode: 0o644}
	to := &Changeset{Space: "s", Files: []FileChange{
		{Path: ".g" + c(0x200d) + "it/hooks/pre-commit", Now: f},
		{Path: "sub/.GIT/config", Now: f},
		{Path: c(0xfeff) + ".Git/hooks/post-checkout", Now: f},
		{Path: "src/main.go", Now: f},
	}}
	steps, err := Between(nil, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || steps[0].Path != "src/main.go" {
		t.Errorf("steps %+v, want only src/main.go", steps)
	}
}
