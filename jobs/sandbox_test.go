package jobs

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
)

// A Sandbox turn's attempt is pinned to the person's own rules, their ask
// and forbid lists whole, under the person's version, and its token names
// that version: control's tool gate and the runner's gateway decide it by
// them. A Copy turn and a Direct turn beside it are pinned to no rules.
func TestSandboxTurnPinsThePersonsRules(t *testing.T) {
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	db, err := settings.OpenDB(filepath.Join(t.TempDir(), settings.DBFile), nil)
	if err != nil {
		t.Fatal(err)
	}
	p, _, _ := db.Policy()
	p.Ask, p.Forbid = []string{"rm"}, []string{"git push", "tool:subagent"}
	p, person, err := db.SetPolicy(p, settings.Any)
	if err != nil {
		t.Fatal(err)
	}
	fr, err := testFolders(t)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Queue: q, Token: mainTok, EnrollToken: enrollTok, Settings: db, Folders: fr})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(func() { srv.Close(); q.Close(); db.Close() })
	r := enroll(t, srv, 3)
	_, copyVersion := settings.NoRules(p)
	for _, c := range []struct {
		name    string
		mode    string
		isolate bool
		wall    string
	}{{"sandbox", queue.ModeSandbox, true, queue.WallSandbox}, {"copy", "", true, queue.WallCopy}, {"direct", "", false, ""}} {
		j := makeJob(t, q, queue.Spec{Harness: "claude", Folder: "/x" + c.name, Isolate: c.isolate, Mode: c.mode, Prompt: "hi"})
		var taken TakenWork
		if code := send(t, srv, r.Token, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: queue.LaneInteractive}, &taken); code != 200 || taken.Attempt == nil || taken.Job.ID != j.ID {
			t.Fatalf("%s: take: %d", c.name, code)
		}
		if taken.Job.Spec.Wall != c.wall {
			t.Fatalf("the job was handed with wall %q, want %s", taken.Job.Spec.Wall, c.wall)
		}
		var st AttemptStarted
		if code := send(t, srv, r.Token, "POST", "/api/v0/runner/attempts/"+taken.Attempt.ID+"/start", AttemptCall{Number: 1}, &st); code != 200 || st.Settings == nil {
			t.Fatalf("%s: start: %d %+v", c.name, code, st)
		}
		got := st.Settings.Permissions
		g, ok := s.TurnGrant(st.Token)
		if !ok {
			t.Fatalf("%s: the turn's token has no grant", c.name)
		}
		if c.mode == queue.ModeSandbox {
			if st.Settings.PermissionsVersion != person || g.Rules != person ||
				strings.Join(got.Ask, ",") != "rm" || strings.Join(got.Forbid, ",") != "git push,tool:subagent" {
				t.Fatalf("a Sandbox turn's pinned rules: %s (grant %s) ask %q forbid %q, want the person's %s", st.Settings.PermissionsVersion, g.Rules, got.Ask, got.Forbid, person)
			}
			continue
		}
		if st.Settings.PermissionsVersion != copyVersion || g.Rules != copyVersion || len(got.Ask) != 0 || len(got.Forbid) != 0 {
			t.Fatalf("a %s turn's pinned rules: %s ask %q forbid %q, want no rules %s", c.name, st.Settings.PermissionsVersion, got.Ask, got.Forbid, copyVersion)
		}
	}
}
