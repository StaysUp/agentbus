package store

import (
	"encoding/json"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

// The kept view lists what OpenHolds lists, in its order, whatever the run
// events and however many arrive between reads: a hold in two sessions, a
// run event with no hold (an older store's) and one with a stored "hold": "",
// a second run.started with another turn, a run.started after its hold
// ended, and a read after the store is opened again.
func TestOpenHoldsNowIsOpenHolds(t *testing.T) {
	for seed := range uint64(4) {
		r := rand.New(rand.NewPCG(seed, 128))
		path := filepath.Join(t.TempDir(), "events.db")
		s := open(t, path)
		check := func(step int) {
			t.Helper()
			want, err := s.OpenHolds(s.Last())
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.OpenHoldsNow()
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("seed %d step %d: view %+v, OpenHolds %+v", seed, step, got, want)
			}
		}
		sessions := []string{"s1", "s2"}
		holds := []string{"", "h1", "h2", "h3"}
		turns := []string{"", "t1", "t2", "t3"}
		kinds := []event.Kind{event.RunStarted, event.RunStarted, event.RunEnded, event.ModelRequested}
		for step := range 600 {
			e := ev(kinds[r.IntN(len(kinds))], sessions[r.IntN(len(sessions))])
			e.Turn = turns[r.IntN(len(turns))]
			if e.Kind != event.ModelRequested {
				e.Hold = holds[r.IntN(len(holds))]
			}
			if e.Kind != event.ModelRequested && e.Hold == "" && r.IntN(2) == 0 {
				appendEmptyHold(t, s, e)
			} else if _, _, err := s.Append(e); err != nil {
				t.Fatal(err)
			}
			if r.IntN(4) == 0 {
				check(step)
			}
			if step == 300 {
				check(step)
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				s = open(t, path)
			}
		}
		check(600)
	}
}

// appendEmptyHold stores e with "hold": "" in its JSON, as no Append writes
// (Hold is omitempty) but a record may hold: with the next seq, under the
// write lock, as appendLocked numbers an event.
func appendEmptyHold(t *testing.T, s *Store, e event.Event) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	e.Seq = s.last + 1
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["hold"] = ""
	if raw, err = json.Marshal(m); err != nil {
		t.Fatal(err)
	}
	if _, err := s.w.Exec(`INSERT INTO events(seq, session, turn, kind, time, client, data) VALUES(?, ?, ?, ?, ?, ?, ?)`,
		e.Seq, e.Session, e.Turn, string(e.Kind), e.Time.UnixNano(), e.Client, string(raw)); err != nil {
		t.Fatal(err)
	}
	s.last = e.Seq
}

// An older store's run events name no hold (NULL), and a record may hold a
// stored "hold": "" as well. OpenHolds counts them as two holds of the
// session, each with its own greatest turn, first seq and end, and so does
// the view: read after every event, read once at the end, and read after
// the store is opened again.
func TestOpenHoldsNowKeepsLegacyHolds(t *testing.T) {
	const none, empty = "-", ""
	type step struct {
		kind       event.Kind
		turn, hold string
		want       []OpenHold // after this step
	}
	null := func(turn string) OpenHold { return OpenHold{Session: "s", Turn: turn} }
	blank := null // a stored "" reads as Hold "" too: the two differ by group
	held := OpenHold{Session: "s", Hold: "h", Turn: "t3"}
	steps := []step{
		{event.RunStarted, "t1", none, []OpenHold{null("t1")}},
		{event.RunStarted, "t2", empty, []OpenHold{null("t1"), blank("t2")}},
		{event.RunStarted, "t3", "h", []OpenHold{null("t1"), blank("t2"), held}},
		// The missing hold's greatest turn moves; its first seq does not.
		{event.RunStarted, "t4", none, []OpenHold{null("t4"), blank("t2"), held}},
		// A lesser turn leaves the "" hold's turn as it was.
		{event.RunStarted, "t0", empty, []OpenHold{null("t4"), blank("t2"), held}},
		// A run.ended with "hold": "" ends that hold, not the missing one.
		{event.RunEnded, "t2", empty, []OpenHold{null("t4"), held}},
		{event.RunStarted, "t5", empty, []OpenHold{null("t4"), held}},
		// A run.ended with no hold ends the missing one only.
		{event.RunEnded, "t4", none, []OpenHold{held}},
		{event.RunStarted, "t6", none, []OpenHold{held}},
	}
	for _, mode := range []string{"every_event", "at_the_end", "reopened"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "events.db")
			s := open(t, path)
			check := func(i int, want []OpenHold) {
				t.Helper()
				base, err := s.OpenHolds(s.Last())
				if err != nil || !reflect.DeepEqual(base, want) {
					t.Fatalf("step %d: OpenHolds %+v %v, want %+v", i, base, err, want)
				}
				got, err := s.OpenHoldsNow()
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("step %d: view %+v %v, want %+v", i, got, err, want)
				}
			}
			check(-1, nil)
			for i, st := range steps {
				e := ev(st.kind, "s")
				e.Turn = st.turn
				switch st.hold {
				case none:
					mustAppend(t, s, e)
				case empty:
					appendEmptyHold(t, s, e)
				default:
					e.Hold = st.hold
					mustAppend(t, s, e)
				}
				if mode == "every_event" {
					check(i, st.want)
				}
			}
			if mode == "reopened" {
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
				s = open(t, path)
			}
			check(len(steps), steps[len(steps)-1].want)
			// The fixture holds both shapes: seq 1 has no hold, seq 2 a "".
			for seq, want := range map[int64]string{1: "null", 2: "text"} {
				var typ string
				if err := s.r.QueryRow(`SELECT COALESCE(json_type(data, '$.hold'), 'null') FROM events WHERE seq = ?`, seq).Scan(&typ); err != nil || typ != want {
					t.Fatalf("seq %d hold is %q %v, want %s", seq, typ, err, want)
				}
			}
		})
	}
}

// A run.started stored after a read is in the next one, as a run.ended stored
// after it closes its hold: the sweep reads both from the record.
func TestOpenHoldsNowSeesLaterRuns(t *testing.T) {
	s := newStore(t)
	if h, err := s.OpenHoldsNow(); err != nil || h != nil {
		t.Fatalf("empty store: %+v %v", h, err)
	}
	start := ev(event.RunStarted, "s")
	start.Turn, start.Hold = "t", "h"
	mustAppend(t, s, start)
	h, err := s.OpenHoldsNow()
	if want := []OpenHold{{Session: "s", Hold: "h", Turn: "t"}}; err != nil || !reflect.DeepEqual(h, want) {
		t.Fatalf("after run.started: %+v %v", h, err)
	}
	end := ev(event.RunEnded, "s")
	end.Turn, end.Hold = "t", "h"
	mustAppend(t, s, end)
	if h, err := s.OpenHoldsNow(); err != nil || h != nil {
		t.Fatalf("after run.ended: %+v %v", h, err)
	}
	// A run.started of the ended hold leaves it ended, as OpenHolds says.
	again := ev(event.RunStarted, "s")
	again.Turn, again.Hold = "t2", "h"
	mustAppend(t, s, again)
	if h, err := s.OpenHoldsNow(); err != nil || h != nil {
		t.Fatalf("after a second run.started: %+v %v", h, err)
	}
}

// A sweep's read of new run events searches events_kind over their range, and
// a new hold's earlier end is a search of events_session_kind, its seq bound
// too: neither reads every event, though the second reads every run.ended of
// the hold's session.
func TestOpenHoldsNowUsesItsIndexes(t *testing.T) {
	s := newStore(t)
	for _, c := range []struct {
		name string
		q    string
		args []any
		want string
	}{
		{"run events of a range", holdRunsSQL, []any{5, 9}, "INDEX events_kind (kind=? AND seq>? AND seq<?)"},
		{"a hold's earlier end", holdEndedSQL, []any{"s", "h", 9}, "INDEX events_session_kind (session=? AND kind=? AND rowid<?)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			plan := planOf(t, s, c.q, c.args...)
			all := strings.Join(plan, " | ")
			if !strings.Contains(all, c.want) {
				t.Errorf("plan lacks %q:\n%s", c.want, all)
			}
			for _, step := range plan {
				if tableScan.MatchString(step) {
					t.Errorf("plan reads the table end to end (%q):\n%s", step, all)
				}
			}
		})
	}
}
