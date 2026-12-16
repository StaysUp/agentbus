package isolation

import "testing"

func TestParseGitVersion(t *testing.T) {
	for line, want := range map[string][2]int{
		"git version 2.37.1 (Apple Git-137.1)\n": {2, 37},
		"git version 2.56.1":                     {2, 56},
		"git version 2.34.1.windows.1":           {2, 34},
		"git version 3.0":                        {3, 0},
		"git version ":                           {},
		"git version x.y":                        {},
		"hub version 2.40":                       {},
		"":                                       {},
	} {
		if got := parseGitVersion(line); got != want {
			t.Errorf("%q = %v, want %v", line, got, want)
		}
	}
}
