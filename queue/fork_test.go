package queue

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

// The first turn of a workspace made from another's copy goes to the machine
// that holds the source's copy, the only one that can make it; with no copy of
// the source anywhere, any runner takes it and its turn says why. Once the
// workspace has a copy of its own, its jobs follow that copy. The fork names
// no machine here, so only the fork rule keeps it from the other machine.
func TestForkGoesToTheSourcesRunner(t *testing.T) {
	q, _ := open(t)
	holder := capsRunner(t, q, nil, &Capabilities{Machine: conA, Wall: walls("copy").Wall})
	src := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	if j := runJob(t, q, holder, Result{}); j.ID != src.ID {
		t.Fatalf("ran %s, want the source's first turn", j.ID)
	}
	other := twinRunner(t, q, &Capabilities{Machine: conB, Wall: walls("copy").Wall})
	fork := Spec{Harness: "claude", Isolate: true, Workspace: "ws_f000000000000001",
		Fork: &Fork{Workspace: ids.WorkspaceID(src.Session), Checkpoint: "base"}}
	j := makeJob(t, q, fork)
	if got := takes(t, q, other); got != "" {
		t.Fatalf("a runner without the source's copy took %s", got)
	}
	if got := takes(t, q, holder); got != j.ID {
		t.Fatalf("the source's runner took %q, want %s", got, j.ID)
	}

	// A source with no copy at all: any runner of the machine takes it.
	orphan := fork
	orphan.Workspace, orphan.Fork = "ws_f000000000000002", &Fork{Workspace: "ws_0000000000000000", Checkpoint: "base"}
	o := makeJob(t, q, orphan)
	if got := takes(t, q, other); got != o.ID {
		t.Fatalf("with no source copy, %q was taken, want %s", got, o.ID)
	}
}

// A workspace made from another's copy is put away once its turn ends, at
// once and even with changes not applied, since they never are. Any other
// workspace's turn end queues nothing.
func TestForkIsPutAwayWhenItsTurnEnds(t *testing.T) {
	c := &clock{t: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)}
	q, err := openRooted(filepath.Join(t.TempDir(), "jobs.db"), c.now, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	st := withRecord(t, q)
	q.ReadAppliedWith(st.Applied)
	q.ReadActivityWith(st.WorkspaceUsedAfter)
	q.ReadPutAwayWith(func() bool { return true })
	rn := capsRunner(t, q, nil, &Capabilities{Machine: conA, Wall: walls("copy").Wall})

	srcJob := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	runJob(t, q, rn, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
	src := ids.WorkspaceID(srcJob.Session)
	const forkWS = ids.WorkspaceID("ws_f000000000000003")
	from := &Fork{Workspace: src, Checkpoint: "base"}
	forkJob := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true, Workspace: forkWS, Fork: from})
	runJob(t, q, rn, Result{Changeset: hexOf('2'), Checkpoint: "cp2"})
	if _, err := q.RegisterRecordOn(DefaultTeam, "turn.ended", Action{Queue: KindPutAway}, "builtin/put_away/turn.ended", 0); err != nil {
		t.Fatal(err)
	}
	recordOutcomes(t, q, st, src)
	recordOutcomes(t, q, st, forkWS)
	for _, j := range []Job{state(t, q, srcJob.ID), state(t, q, forkJob.ID)} {
		if _, _, err := st.Append(event.Event{ID: "evt_tn_" + j.ID, Kind: event.TurnEnded, Time: c.now(), Turn: j.Turn, State: "finished"}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(kind string, after int64, limit int) ([]RecordEvent, error) {
		evs, err := st.EventsOfKind(kind, after, limit)
		var out []RecordEvent
		for _, e := range evs {
			out = append(out, RecordEvent{ID: e.ID, Seq: e.Seq, Time: e.Time, Workspace: e.Workspace, Turn: e.Turn})
		}
		return out, err
	}
	where := func(ws string) (DeliverTo, bool, error) {
		to := DeliverTo{Workspace: ws, Machine: conA, Isolate: true}
		if ws == string(forkWS) {
			to.Fork = from
		}
		return to, ws == string(src) || ws == string(forkWS), nil
	}
	after := func(string) (time.Duration, bool) { return 30 * time.Minute, true }
	if n, err := q.FireRecordOns(DefaultTeam, read, where, after); err != nil || n != 1 {
		t.Fatalf("fired %d (%v), want one put-away", n, err)
	}
	var id string
	if err := q.db.QueryRow(`SELECT id FROM jobs WHERE kind = 'put_away'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	p := state(t, q, id)
	if p.Spec.Workspace != forkWS || p.Spec.Fork == nil || p.NotBefore == nil || !p.NotBefore.Equal(c.now()) {
		t.Fatalf("put-away %+v, want the fork's, due now", p.Spec)
	}
	if j, _ := take(t, q, rn); j.ID != p.ID {
		t.Fatalf("took %s (%s), want the fork's put-away though its changes are not applied", j.ID, j.Kind)
	}
}

// A fork made for an asked session (such as a review of a Copy workspace)
// follows the asked put-away rule: it is put away when its turn ends with no
// changes, and kept until discarded when its turn changed files.
func TestAskedForkPutAwayFollowsAskedRule(t *testing.T) {
	for _, tc := range []struct {
		name     string
		changes  event.TurnChanges
		cs       string
		wantKept string
	}{
		{
			name:    "no changes",
			changes: event.TurnChanges{Isolated: true, From: "base", To: "base", Count: 0, Files: []event.ChangedFile{}},
			cs:      hexOf('0'),
		},
		{
			name:     "with changes",
			changes:  event.TurnChanges{Isolated: true, From: "base", To: "cp2", Count: 1, Files: []event.ChangedFile{{Path: "reviewer.txt", Change: "added"}}},
			cs:       hexOf('2'),
			wantKept: KeptUnapplied,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &clock{t: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)}
			q, err := openRooted(filepath.Join(t.TempDir(), "jobs.db"), c.now, "own_0123456789abcdef")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { q.Close() })
			st := withRecord(t, q)
			q.ReadAppliedWith(st.Applied)
			q.ReadActivityWith(st.WorkspaceUsedAfter)
			q.ReadPutAwayWith(func() bool { return true })
			rn := capsRunner(t, q, nil, &Capabilities{Machine: conA, Wall: walls("copy").Wall})

			srcJob := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
			runJob(t, q, rn, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
			src := ids.WorkspaceID(srcJob.Session)
			const forkWS = ids.WorkspaceID("ws_f000000000000004")
			from := &Fork{Workspace: src, Checkpoint: "cp1"}
			forkJob := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true, Workspace: forkWS, Fork: from, Asked: true})
			runJob(t, q, rn, Result{Changeset: tc.cs, Checkpoint: tc.changes.To})
			if _, err := q.RegisterRecordOn(DefaultTeam, "turn.ended", Action{Queue: KindPutAway}, "builtin/put_away/turn.ended", 0); err != nil {
				t.Fatal(err)
			}
			recordOutcomes(t, q, st, src)
			fj := state(t, q, forkJob.ID)
			ch := tc.changes
			for _, ev := range []event.Event{
				{ID: "started_" + fj.ID, Kind: event.TurnStarted, Time: c.now(), Session: fj.Session, Turn: fj.Turn, Workspace: string(forkWS)},
				{ID: "evt_tc_" + fj.ID, Kind: event.TurnChanged, Time: c.now(), Session: fj.Session, Turn: fj.Turn, Changes: &ch, Changeset: tc.cs, Checkpoint: ch.To},
				{ID: "evt_tn_" + fj.ID, Kind: event.TurnEnded, Time: c.now(), Turn: fj.Turn, State: "finished"},
			} {
				if _, _, err := st.Append(ev); err != nil {
					t.Fatal(err)
				}
			}
			read := func(kind string, after int64, limit int) ([]RecordEvent, error) {
				evs, err := st.EventsOfKind(kind, after, limit)
				var out []RecordEvent
				for _, e := range evs {
					out = append(out, RecordEvent{ID: e.ID, Seq: e.Seq, Time: e.Time, Workspace: e.Workspace, Turn: e.Turn})
				}
				return out, err
			}
			where := func(ws string) (DeliverTo, bool, error) {
				if ws != string(forkWS) {
					return DeliverTo{}, false, nil
				}
				return DeliverTo{Workspace: ws, Machine: conA, Isolate: true, Fork: from, Asked: true}, true, nil
			}
			after := func(string) (time.Duration, bool) { return 30 * time.Minute, true }
			if n, err := q.FireRecordOns(DefaultTeam, read, where, after); err != nil || n != 1 {
				t.Fatalf("fired %d (%v), want one put-away", n, err)
			}
			var id string
			if err := q.db.QueryRow(`SELECT id FROM jobs WHERE kind = 'put_away'`).Scan(&id); err != nil {
				t.Fatal(err)
			}
			if tc.wantKept == "" {
				if j, _ := take(t, q, rn); j.ID != id {
					t.Fatalf("took %s (%s), want put-away %s", j.ID, j.Kind, id)
				}
				return
			}
			if j, _, ok, _, err := q.Take(rn.ID, lease, LaneInteractive); err != nil || ok {
				t.Fatalf("took %s (%s), want kept: err %v", j.ID, j.Kind, err)
			}
			kept(t, q, id, tc.wantKept)
		})
	}
}
