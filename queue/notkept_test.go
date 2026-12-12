package queue

import (
	"errors"
	"reflect"
	"testing"

	"github.com/staysup/agentbus/event"
)

// Adapted from Ahmed El Nashar's two reported cases in #262. These queue
// checks use the real record and a controlled clock; the process-level
// reproduction verifies the files a runner preserves or resets.
func TestUnrecordedWorkPreventsPutAwayAndNeedsDiscard(t *testing.T) {
	for name, changes := range map[string]*event.TurnChanges{
		"unreadable checkpoint": {Error: "the workspace could not be read at the end"},
		"refused upload":        {Isolated: true, From: "cp1", To: "cp2", Count: 1},
	} {
		t.Run(name, func(t *testing.T) {
			r := newPutAwayRig(t, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
			st, err := r.st.Applied(r.ws)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.q.RegisterRecordOn(DefaultTeam, "workspace.applied", Action{Queue: KindPutAway}, "test/applied", 0); err != nil {
				t.Fatal(err)
			}
			for _, e := range []event.Event{
				{ID: "start_t2", Kind: event.TurnStarted, Session: string(r.ws), Workspace: string(r.ws), Turn: "t2"},
				{ID: "changed_t2", Kind: event.TurnChanged, Session: string(r.ws), Turn: "t2", Changes: changes},
				{ID: "apply_t1", Kind: event.WorkspaceApplied, Workspace: string(r.ws), Turn: st.Head(),
					Applied: &event.Applied{Result: "applied", To: hexOf('1'), Turns: []string{st.Head()}}},
			} {
				e.Time = r.c.now()
				if _, _, err := r.st.Append(e); err != nil {
					t.Fatal(err)
				}
			}
			if n, err := r.fire(); err != nil || n != 1 {
				t.Fatalf("put-away queued: %d, %v", n, err)
			}
			var id string
			if err := r.q.db.QueryRow(`SELECT id FROM jobs WHERE kind = 'put_away'`).Scan(&id); err != nil {
				t.Fatal(err)
			}
			r.c.add(quiet)
			r.takeNone(t)
			kept(t, r.q, id, KeptUnapplied)

			// Discard now queues the real reset to the last applied checkpoint.
			// Refresh the runner's presence after advancing the quiet clock.
			if _, err := r.q.RunnerBeat(r.rn.ID, Beat{}); err != nil {
				t.Fatal(err)
			}
			d, created, err := r.q.Discard(DefaultTeam, r.ws, conA, nil)
			if err != nil || !created || d.Spec.Restore != "cp1" {
				t.Fatalf("discard was not a real reset: %+v, created %v, %v", d.Spec, created, err)
			}
			if dropped, err := r.q.DroppedTurns(DefaultTeam, r.ws); err != nil || !reflect.DeepEqual(dropped, []string{"t2"}) {
				t.Fatalf("dropped turns %v, %v", dropped, err)
			}
			j, a := take(t, r.q, r.rn)
			if j.ID != d.ID {
				t.Fatalf("took %s, want discard %s", j.ID, d.ID)
			}
			if _, _, err := r.q.Start(r.rn.ID, a.ID, a.Number, lease); err != nil {
				t.Fatal(err)
			}
			if err := r.q.MarkDiscarded(DefaultTeam, d.ID, []string{"t2"}); err != nil {
				t.Fatal(err)
			}
			if _, err := r.q.End(r.rn.ID, a.ID, a.Number, Finish{Status: Finished}); err != nil {
				t.Fatal(err)
			}
			r.record(t)
			if _, _, err := r.q.Discard(DefaultTeam, r.ws, conA, nil); !errors.Is(err, ErrAllApplied) {
				t.Fatalf("after the real reset, another discard: %v", err)
			}
			if n, err := r.fire(); err != nil || n != 1 {
				t.Fatalf("discard did not queue cleanup: %d, %v", n, err)
			}
			r.c.add(quiet)
			if j, _ := take(t, r.q, r.rn); j.Kind != KindPutAway {
				t.Fatalf("settled copy was not put away: %s", j.Kind)
			}
		})
	}
}

func TestForkPutAwayNeedsItsWorkRecorded(t *testing.T) {
	r := newPutAwayRig(t, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
	check := func(want string) {
		t.Helper()
		tx, err := r.q.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		why, err := r.q.putAwayWhy(tx, DefaultTeam, "put-away", r.ws, true, false, &Because{Seq: r.st.Last()})
		if rollback := tx.Rollback(); rollback != nil {
			t.Fatal(rollback)
		}
		if err != nil || why != want {
			t.Fatalf("fork cleanup: %q, %v; want %q", why, err, want)
		}
	}
	// A fork's recorded work need not be applied, as before.
	check("")
	for _, e := range []event.Event{
		{ID: "s2", Kind: event.TurnStarted, Session: string(r.ws), Workspace: string(r.ws), Turn: "t2"},
		{ID: "c2", Kind: event.TurnChanged, Session: string(r.ws), Turn: "t2",
			Changes: &event.TurnChanges{Error: "the workspace could not be read at the end"}},
	} {
		e.Time = r.c.now()
		if _, _, err := r.st.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	check(KeptUnapplied)
}
