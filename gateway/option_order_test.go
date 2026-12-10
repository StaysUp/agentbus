package gateway

import "testing"

// Forbid and Ask entries with options match other spellings of those options
// (#351): order, short clusters, long names, options after operands, and the
// usual aliases. Allow stays an exact word sequence.
func TestOptionOrder(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"rm -rf", "git push --force"}, Unlisted: Ask}
	for _, l := range []string{
		"rm -rf ~",
		"rm -fr ~",
		"rm -r -f ~",
		"rm -f -r ~",
		"rm -Rf ~",
		"rm --recursive --force ~",
		"rm --force --recursive ~",
		"rm x -rf ~",
		"git push --force",
		"git push origin --force",
		"git push --force origin",
		"git push -f origin",
		"git push origin -f",
		"git push origin +main",
	} {
		if d, rule := DecideCommand(r, l); d != Refuse {
			t.Errorf("%q: decided %v (rule %q); want Refuse", l, d, rule)
		}
	}
	for _, l := range []string{
		"rm -r ~",
		"rm -r build",
		"rm -f ~",
		"rm --recursive build",
		"git push origin main",
		"git push --force-with-lease origin",
		"ls -fr",
	} {
		if d, rule := DecideCommand(r, l); d != Allow {
			t.Errorf("%q: decided %v (rule %q); want Allow", l, d, rule)
		}
	}
	// An unknown word can still be the entry's options (as before #351).
	for _, l := range []string{"rm $FLAGS", `rm "$FLAGS"`, "rm ~"} {
		if d, _ := DecideCommand(r, l); d != Refuse {
			t.Errorf("%q: decided %v; want Refuse", l, d)
		}
	}

	ask := Rules{Allow: []string{"*"}, Ask: []string{"rm -rf", "git push --force"}, Unlisted: Allow}
	for _, l := range []string{"rm -fr x", "rm -r -f x", "git push -f origin", "git push origin --force", "git push origin +main"} {
		if d, _ := DecideCommand(ask, l); d != Ask {
			t.Errorf("Ask %q: decided %v; want Ask", l, d)
		}
	}

	// Allow still needs the entry's exact spelling.
	allow := Rules{Allow: []string{"rm -rf", "git push --force"}, Unlisted: Refuse}
	for _, l := range []string{"rm -fr ~", "rm -r -f ~", "git push origin --force", "git push -f origin"} {
		if d, _ := DecideCommand(allow, l); d != Refuse {
			t.Errorf("Allow exact %q: decided %v; want Refuse", l, d)
		}
	}
	for _, l := range []string{"rm -rf ~", "git push --force origin"} {
		if d, _ := DecideCommand(allow, l); d != Allow {
			t.Errorf("Allow exact %q: decided %v; want Allow", l, d)
		}
	}
}
