package agents

import (
	"errors"
	"strings"
	"testing"

	"github.com/staysup/agentbus/needs"
	"github.com/staysup/agentbus/settings"
)

// An agent's own needs are set when it is made and changed by an edit as its
// memory is: absent keeps them, an empty list clears them. Each is held to the
// check a package's needs.runner gets, and kept as that check reads it.
func TestAnAgentsOwnNeeds(t *testing.T) {
	dir := t.TempDir()
	s, db := openAt(t, dir)
	on := needs.RunnerNeed{Name: "always_on", How: "  Set the label always_on on the server.  "}
	a, err := s.Create(Fields{Mode: settings.ModeDirect, Name: "Nightly", Harness: Claude, Access: Subscription, Needs: []needs.RunnerNeed{on}})
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Needs) != 1 || a.Needs[0].How != "Set the label always_on on the server." {
		t.Fatalf("made with %+v", a.Needs)
	}
	base := Fields{Name: "Nightly", Harness: Claude, Access: Subscription}
	if u, err := s.Update(a.ID, base); err != nil || len(u.Needs) != 1 {
		t.Fatalf("an edit that leaves needs out: %+v %v", u.Needs, err)
	}
	linux := base
	linux.Needs = []needs.RunnerNeed{on, {OS: "linux", How: "Use a Linux machine."}}
	if u, err := s.Update(a.ID, linux); err != nil || len(u.Needs) != 2 {
		t.Fatalf("an edit that adds one: %+v %v", u.Needs, err)
	}
	if got := strings.Join(db.changes[len(db.changes)-1].Keys, ","); got != string(a.ID)+".needs" {
		t.Errorf("the edit's change names %s", got)
	}
	reopened, _ := openAt(t, dir)
	if g, err := reopened.Get(a.ID); err != nil || len(g.Needs) != 2 || g.Needs[1].OS != "linux" {
		t.Fatalf("reopened %+v %v", g.Needs, err)
	}
	cleared := base
	cleared.Needs = []needs.RunnerNeed{}
	if u, err := s.Update(a.ID, cleared); err != nil || u.Needs != nil {
		t.Fatalf("an edit that clears them: %+v %v", u.Needs, err)
	}
	for _, c := range []struct {
		list []needs.RunnerNeed
		want string
	}{
		{[]needs.RunnerNeed{{Name: "always_on"}}, "needs[0].how: must be plain text, not empty"},
		{[]needs.RunnerNeed{{Name: "Always On", How: "h"}}, "needs[0].name: is required"},
		{[]needs.RunnerNeed{{Name: "claude", Version: "latest", How: "h"}}, "needs[0].version: must be a version range"},
		{[]needs.RunnerNeed{{OS: "plan9", How: "h"}}, "needs[0].os: must be linux, darwin (macOS) or windows"},
		{[]needs.RunnerNeed{on, on}, "needs[1].name: always_on is listed twice"},
		{[]needs.RunnerNeed{{OS: "linux", How: "h"}, {OS: "darwin", How: "h"}}, "needs[1].os: is listed twice"},
		{[]needs.RunnerNeed{{Name: "x", How: "h", URL: "http://example.invalid/"}}, "needs[0].url: must be an https address"},
		{[]needs.RunnerNeed{{Name: "x", How: "Set $inputs.x"}}, "needs[0].how: takes no input"},
	} {
		f := base
		f.Needs = c.list
		var bad *Invalid
		if _, err := s.Update(a.ID, f); !errors.As(err, &bad) || !strings.HasPrefix(bad.Why, c.want) {
			t.Errorf("%+v: %v, want %s", c.list, err, c.want)
		}
		if field, _ := CheckField(&f); field != "needs" {
			t.Errorf("%+v: refused on %q", c.list, field)
		}
	}
	if g, _ := s.Get(a.ID); g.Needs != nil {
		t.Errorf("a refused edit changed the needs to %+v", g.Needs)
	}
}
