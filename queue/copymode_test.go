package queue

import (
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/ids"
)

// A continuation an older build queued names only its session: no isolate,
// no wall stamp. The runner runs it in the session's copy, so the queue reads
// it as a Copy turn too once it opens, and its token's grant (jobs.TurnGrant,
// from TurnMode), its wall and its rules all say Copy. Before this the grant
// read such a turn as Direct, with a Direct turn's reach and apply, while the
// runner walled it (found in review 2026-12-08, t_f712813f68f84d63). A turn
// of a session that works in its folder stays Direct.
func TestOlderCopyContinuationOpensAsCopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.db")
	q, err := openRooted(path, nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	r, err := q.RegisterRunner(DefaultTeam, "r", nil, HashToken(NewID("abr_")), nil)
	if err != nil {
		t.Fatal(err)
	}
	copied := makeJob(t, q, Spec{Harness: "claude", Session: ids.SessionID("s_copied"), Folder: "/x"})
	direct := makeJob(t, q, Spec{Harness: "claude", Session: ids.SessionID("s_direct"), Folder: "/y"})
	for _, c := range []struct{ id, kind string }{{"s_copied", WorkspaceCopy}, {"s_direct", WorkspaceFolder}} {
		if _, err := q.db.Exec(`INSERT INTO copies(id, team, runner, kind, folder, created) VALUES(?,?,?,?,?,0)`,
			c.id, DefaultTeam, r.ID, c.kind, "/x"); err != nil {
			t.Fatal(err)
		}
	}
	if j, _ := q.Get(DefaultTeam, copied.ID); TurnMode(j.Kind, j.Spec) != ModeDirect {
		t.Fatalf("the test needs a continuation that reads as Direct before the upgrade, got %q", TurnMode(j.Kind, j.Spec))
	}
	q.Close()

	q, err = openRooted(path, nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	j, err := q.Get(DefaultTeam, copied.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m := TurnMode(j.Kind, j.Spec); m != ModeCopy || WallOf(j.Kind, j.Spec) != WallCopy || j.Spec.Wall != WallCopy || RulesApply(j.Kind, j.Spec) {
		t.Errorf("the older copy continuation: mode %q, wall %q, want Copy in the Copy wall under no rules", m, j.Spec.Wall)
	}
	if j, err := q.Get(DefaultTeam, direct.ID); err != nil || TurnMode(j.Kind, j.Spec) != ModeDirect {
		t.Errorf("a continuation in its folder: mode %q (%v), want Direct", TurnMode(j.Kind, j.Spec), err)
	}
}
