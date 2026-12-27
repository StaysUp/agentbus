package agents

import "testing"

func TestNameWhyRefusesHiddenCharacters(t *testing.T) {
	for _, n := range []string{"a\x1b[31mb", "a\tb", "a\u2028b", "a\u202eb", "a\u2067b"} {
		if NameWhy(n) == "" {
			t.Errorf("%q was taken", n)
		}
	}
	// Emoji and right-to-left names stay.
	for _, n := range []string{"reviewer", "👩\u200d💻 dev", "مراجع", "בודק"} {
		if why := NameWhy(n); why != "" {
			t.Errorf("%q: %s", n, why)
		}
	}
}
