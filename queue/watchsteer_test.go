package queue

import (
	"encoding/json"
	"testing"
)

// A coordinator asks a builder, and the builder asks a worker. While the
// worker runs, a message is sent to its session, and it ends as a note or is
// withdrawn: it makes no turn, so the worker's on has no turn.ended to read
// for it. The builder's done on counted that job as a turn it had yet to
// read, so the builder looked busy for good and its result stayed held: the
// coordinator never heard.
func TestAMessageThatNeverRanDoesNotHoldBackAResult(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(t *testing.T, q *Queue, r Runner, a Attempt, worker, msg Job, note int64)
	}{
		{"a message given to the worker's turn as a note", func(t *testing.T, q *Queue, r Runner, a Attempt, worker, msg Job, note int64) {
			claim(t, q, r, a, note)
			if _, err := q.End(r.ID, a.ID, a.Number, firstEnd(worker, Finish{Status: Finished, Notes: []int64{note}, Result: resultOf(worker)})); err != nil {
				t.Fatal(err)
			}
			if state, _ := MessageState(get(t, q, msg.ID)); state != MessageDelivered {
				t.Fatalf("the message is %s, want delivered", state)
			}
		}},
		{"a message the person withdrew", func(t *testing.T, q *Queue, r Runner, a Attempt, worker, msg Job, note int64) {
			if _, err := q.Cancel(DefaultTeam, msg.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := q.End(r.ID, a.ID, a.Number, firstEnd(worker, Finish{Status: Finished, Result: resultOf(worker)})); err != nil {
				t.Fatal(err)
			}
			if state, _ := MessageState(get(t, q, msg.ID)); state != MessageWithdrawn {
				t.Fatalf("the message is %s, want withdrawn", state)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, _ := open(t)
			r := runner(t, q, 5)
			read, last := endedRecord(t, q)
			q.ReadReplyWith(func(session, turn string) (string, error) { return "reply of " + turn, nil })

			coord := job(t, q, "")
			_, ca := take(t, q, r)
			if _, _, err := q.Start(r.ID, ca.ID, ca.Number, lease); err != nil {
				t.Fatal(err)
			}
			builder, err := askTurn(q, asked(coord.Session, coord.Turn, coord.Session, 1), "")
			if err != nil {
				t.Fatal(err)
			}
			worker, err := askTurn(q, asked(builder.Session, builder.Turn, coord.Session, 2), "")
			if err != nil {
				t.Fatal(err)
			}
			// The builder's copy is kept, so its session takes the worker's result.
			if _, err := q.db.Exec(`INSERT INTO copies(id, team, runner, kind, folder, created) VALUES(?,?,?,?,?,0)`,
				string(builder.Session), DefaultTeam, r.ID, "overlay", "/x"); err != nil {
				t.Fatal(err)
			}
			attempts := map[string]Attempt{}
			for range 2 {
				j, a := take(t, q, r)
				attempts[j.ID] = a
				if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
					t.Fatal(err)
				}
			}
			for _, w := range []struct{ over, into, turn string }{
				{string(worker.Session), string(builder.Session), builder.Turn},
				{string(builder.Session), string(coord.Session), coord.Turn},
			} {
				if _, err := q.RegisterWatchOn(DefaultTeam, OnTurnCompleted, OnFilter{Session: w.over}, w.into, OnReportDone, "",
					Maker{Session: w.into, Turn: w.turn}, &testLimits, last()); err != nil {
					t.Fatal(err)
				}
			}
			fire := func() {
				t.Helper()
				for range 3 {
					if _, err := q.FireWatchOns(DefaultTeam, read, nil, nil, nil); err != nil {
						t.Fatal(err)
					}
				}
			}

			wa := attempts[worker.ID]
			msg := message(t, q, worker.Session, Spec{Harness: "claude", Folder: "/x", Isolate: true, Prompt: "and the docs"}, Links{})
			notes, err := q.AttemptNotes(r.ID, wa.ID, wa.Number, true)
			if err != nil || len(notes) != 1 {
				t.Fatalf("the worker's notes: %v, %v; want one", notes, err)
			}
			ba := attempts[builder.ID]
			if _, err := q.End(r.ID, ba.ID, ba.Number, Finish{Status: Finished, Result: resultOf(builder)}); err != nil {
				t.Fatal(err)
			}
			tc.end(t, q, r, wa, worker, msg, notes[0].ID)

			fire()
			into := deliveriesOf(t, q, builder.Session)
			if len(into) != 1 {
				t.Fatalf("the worker's result into the builder: %d deliveries, want 1", len(into))
			}
			runEnd(t, q, r, into[0])
			fire()
			if got := deliveriesOf(t, q, coord.Session); len(got) != 1 {
				t.Fatalf("the coordinator got %d results, want 1: the builder's stays held", len(got))
			}
		})
	}
}

// resultOf is the result of a finished turn j, as a runner sends it.
func resultOf(j Job) json.RawMessage {
	return json.RawMessage(`{"session":"` + j.Session + `","state":"finished"}`)
}
