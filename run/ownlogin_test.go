package run

import "testing"

// A vendor resume is taken only when the turn runs in the home its last turn
// ran in (review of slice 5: a key turn after an own-login turn picked the
// clean home with the real home's resume id).
func TestResumeElsewhere(t *testing.T) {
	for _, c := range []struct {
		clean, personal, nowOwn, lastOwn, want bool
	}{
		// A compute runner: a key turn always runs in its clean home.
		{false, false, false, true, true},  // key after own login, the home made now (review of slice 5)
		{true, false, false, true, true},   // key after own login, the home there from an earlier key turn
		{true, false, false, false, false}, // key after key: the clean home both times
		{false, false, false, false, true}, // key after key, the home removed: the resume went with it
		{true, false, true, false, true},   // own login after a key turn
		{true, false, true, true, true},    // a plan session from before 0.6.11 ran in the clean home
		{false, false, true, true, false},  // own login after own login: the real home both times
		{false, false, true, false, true},  // own login after a key turn whose clean home is gone now (CodeRabbit)
		// A personal runner: a key turn with no clean home runs in the real home.
		{false, true, false, true, false},  // key after own login: the real home both times
		{false, true, false, false, false}, // key after key, no clean home
		{true, true, false, false, false},  // key after key in the clean home
		{true, true, false, true, true},    // key in the clean home after own login
		{true, true, true, false, true},    // own login after a key turn in the clean home
		{false, true, true, false, false},  // own login after a key turn in the real home
	} {
		if got := resumeElsewhere(c.clean, c.personal, c.nowOwn, c.lastOwn); got != c.want {
			t.Errorf("clean %v, personal %v, now own %v, last own %v: %v, want %v", c.clean, c.personal, c.nowOwn, c.lastOwn, got, c.want)
		}
	}
}
