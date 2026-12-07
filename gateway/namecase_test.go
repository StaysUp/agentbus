package gateway

import "testing"

// macOS disks are case-insensitive by default, so the shell finds git for
// GIT and rm for RM. A forbid or ask entry must match the program however its
// name is cased.
func TestProgramNameCaseOnACaseInsensitiveDisk(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"git push", "rm"}, Ask: []string{"curl"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{"GIT push origin main", Refuse},
		{"Git push origin main", Refuse},
		{"/usr/bin/GIT push", Refuse},
		{"RM -rf build", Refuse},
		{"CURL https://example.com", Ask},
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("classify(%q) = %s; want %s", tc.line, decName[dec], decName[tc.want])
		}
	}
}

// A rule that spells git in capitals reads git's options as one spelled in
// lower case does: GIT push forbids git -C . push too.
func TestGitRuleInAnyCaseReadsGitOptions(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"GIT push"}, Unlisted: Ask}
	for _, tc := range []struct {
		line string
		want Decision
	}{
		{"git push", Refuse},
		{"git -C . push", Refuse},
		{"GIT -C repo push origin main", Refuse},
		{"git -C . status", Allow},
	} {
		if dec, _ := classify(r, tc.line); dec != tc.want {
			t.Errorf("classify(%q) = %s; want %s", tc.line, decName[dec], decName[tc.want])
		}
	}
}

// decName names a Decision in a test failure.
var decName = map[Decision]string{Allow: "allow", Ask: "ask", Refuse: "refuse"}
