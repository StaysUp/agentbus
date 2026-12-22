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

// Every name git refuses as .git is .git, and the names beside them that git
// keeps are not. The first rows are git's own list (git 2.37.1,
// t/t1014-read-tree-confusing.sh; its "." and ".." rows are refused for being
// . and .., not .git, so they are not here). A backslash is a separator on
// Windows, so git also reads the name from after each one (read-cache.c
// verify_path_internal).
func TestIsDotGitMatchesGit(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{
		// git's t1014 list
		{".git", true},
		{".GIT", true},
		{c(0x200c) + ".Git", true},
		{".gI" + c(0x200c) + "T", true},
		{".GiT" + c(0x200c), true},
		{"git~1", true},
		{".git. ", true},
		{`.\.GIT\foobar`, true},
		{`.git\foobar`, true},
		{".git...:alternate-stream", true},
		// NTFS: the 8.3 name in any case, trailing dots and spaces, a stream
		{"GIT~1", true},
		{"Git~1", true},
		{".git.", true},
		{".git ", true},
		{".GIT . .", true},
		{"git~1.", true},
		{"git~1 ", true},
		{".git::$INDEX_ALLOCATION", true},
		{".git:", true},
		{"git~1:stream", true},
		{`git~1\hooks`, true},
		{`x\git~1`, true},
		{`a\b\.git.`, true},
		// what git keeps
		{"git~2", false},
		{"git~10", false},
		{"git~", false},
		{"git~1x", false},
		{"git-1", false},
		{"git", false},
		{".git.x", false},
		{".git x", false},
		{".git" + c(0x200c) + ".", false},
		{"git" + c(0x200c) + "~1", false},
		{`x\y`, false},
		{`\.gitx`, false},
		{".gitignore", false},
	} {
		if got := IsDotGit(tc.name); got != tc.want {
			t.Errorf("IsDotGit(%+q) = %v, want %v", tc.name, got, tc.want)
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
		{Path: "git~1/hooks/pre-commit", Now: f},
		{Path: "sub/GIT~1/config", Now: f},
		{Path: ".git. /hooks/pre-commit", Now: f},
		{Path: "sub/.git::$INDEX_ALLOCATION/config", Now: f},
		{Path: `.git\hooks\pre-commit`, Now: f},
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
