package store

import (
	"strings"
	"testing"
)

// A first message's title is its first line with text, its markdown dropped;
// a rename's is kept as given (issue: agentbus-cockpit #203).
func TestTitleOfFirstMessage(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"plain", "fix the login bug", "fix the login bug"},
		{"first line only", "Build landing L2\nRead first: /Users/me/plan.md", "Build landing L2"},
		{"blank lines first", "\n\n  \r\n fix the bug \n later", "fix the bug"},
		{"line separators", "one\u2028two\u2029three\u0085four", "one"},
		{"spaces inside", "fix   the\tlogin  bug", "fix the login bug"},
		{"heading", "## Build landing L2", "Build landing L2"},
		{"heading closed", "# Title #", "Title"},
		{"hash not a heading", "#203 is the issue", "#203 is the issue"},
		{"bold", "**Read first:** the plan", "Read first: the plan"},
		{"bold underscores", "__Read__ it", "Read it"},
		{"strike", "~~old~~ new", "old new"},
		{"code", "run `make gate` now", "run make gate now"},
		{"link", "see [the plan](https://x.test/p) first", "see the plan first"},
		{"image", "![logo](a.png) Brand", "logo Brand"},
		{"autolink", "open <https://x.test/a>", "open https://x.test/a"},
		{"dash list", "- add tests", "add tests"},
		{"star list", "* add tests", "add tests"},
		{"plus list", "+ add tests", "add tests"},
		{"ordered list", "1. add tests", "add tests"},
		{"ordered paren", "2) add tests", "add tests"},
		{"task", "- [ ] add tests", "add tests"},
		{"task done", "- [x] add tests", "add tests"},
		{"quote", "> keep it small", "keep it small"},
		{"nested quote", "> > - **keep** it", "keep it"},
		{"fence skipped", "```go\nfmt.Println()\n```", "fmt.Println()"},
		{"tilde fence skipped", "~~~\ncode\n~~~", "code"},
		{"rule skipped", "---\nthe task", "the task"},
		{"star rule skipped", "* * *\nthe task", "the task"},
		{"marks only line skipped", "**\nthe task", "the task"},
		{"single marks stay", "fix snake_case and *.go", "fix snake_case and *.go"},
		{"code span on one line is text", "```fix login```\ndetails", "fix login"},
		{"code span keeps its marks", "Pass `**kwargs` on", "Pass **kwargs on"},
		{"double backtick span", "run ``a `b` c`` now", "run a `b` c now"},
		{"underscores inside a word stay", "Fix foo__bar", "Fix foo__bar"},
		{"two underscore runs", "__a__ __b__", "a b"},
		{"unpaired bold stays", "2**10 is big", "2**10 is big"},
		{"quoted fence skipped", "> ```go\n> fmt.Println()\n> ```", "fmt.Println()"},
		{"listed fence skipped", "- ```\n  code", "code"},
		{"trailing hash not a heading", "Explain the operator #", "Explain the operator #"},
		{"only marks keeps words", "**", "**"},
		{"only marks on lines", "---\n\n***", "--- ***"},
		{"issue example", "Build landing L2 …: policy lines on keys decide. **Read first:** /Users/me/x.md\nmore", "Build landing L2 …: policy lines on keys decide. Read first: /Users/me/x.md"},
	} {
		if got := titleOf(true, c.in); got != c.want {
			t.Errorf("%s: titleOf(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

// The cut to TitleRunes comes after the markdown is dropped, so the marks do
// not use up the room.
func TestTitleOfCutsAfterMarks(t *testing.T) {
	words := strings.Repeat("ж", TitleRunes)
	if got := titleOf(true, "**"+words+"**"); got != words {
		t.Errorf("marks used up the room: got %q", got)
	}
	if got, want := titleOf(true, "**"+words+"ж**"), strings.Repeat("ж", TitleRunes-1)+"…"; got != want {
		t.Errorf("long: got %q, want %q", got, want)
	}
	exact := strings.Repeat("a", TitleRunes)
	if got := titleOf(true, "## "+exact); got != exact {
		t.Errorf("exact: got %q", got)
	}
}

// A rename's title, and one a session was created with, stay as given:
// markdown included.
func TestTitleOfRenameKept(t *testing.T) {
	for _, in := range []string{"**Bold** name", "# kept", "- also kept"} {
		if got := titleOf(false, in); got != in {
			t.Errorf("titleOf(false, %q) = %q", in, got)
		}
	}
}
