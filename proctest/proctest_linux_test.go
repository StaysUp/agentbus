package proctest

import "testing"

// The state letter follows the last ")": a command name may hold spaces and
// parentheses of its own.
func TestFromStat(t *testing.T) {
	for _, c := range []struct {
		line string
		want State
	}{
		{"42 (cat) S 1 42 42 0 -1", Running},
		{"42 (cat) R 1 42 42 0 -1", Running},
		{"42 (cat) Z 1 42 42 0 -1", Zombie},
		{"42 (cat) X 1 42 42 0 -1", Gone},
		{"42 (a) Z (b) S 1 42 42 0 -1", Running},
		{"42 (a) S (b) Z 1 42 42 0 -1", Zombie},
		{"42 (cat", Gone},
		{"", Gone},
	} {
		if got := fromStat(c.line); got != c.want {
			t.Errorf("%q: %s, want %s", c.line, got, c.want)
		}
	}
}
