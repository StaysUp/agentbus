package queue

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// machineTold is a record of the machines' facts as control tells them
// (jobs/due.go), one line each: settle writes what is due into it, and
// checks that each machine's gone and back take turns, a gone first.
type machineTold struct {
	t     *testing.T
	lines []string
	last  map[string]string
}

func (m *machineTold) settle(q *Queue) {
	m.t.Helper()
	if m.last == nil {
		m.last = map[string]string{}
	}
	if _, err := q.SettleDue(100, func(d Due) error {
		line := ""
		switch d.What {
		case DueRunnerNamed:
			line = "enrolled " + d.Machine
		case DueRunnerGone, DueRunnerBack:
			kind := strings.TrimPrefix(d.What, "runner.")
			if was := m.last[d.Machine]; was == kind || (was == "" && kind == "back") {
				m.t.Errorf("%s of %s after %q", kind, d.Machine, was)
			}
			m.last[d.Machine] = kind
			line = kind + " " + d.Machine
		default:
			return nil
		}
		if line != "" {
			m.lines = append(m.lines, line)
		}
		return nil
	}, nil); err != nil {
		m.t.Fatal(err)
	}
}

// of is the lines that name s, in order.
func (m *machineTold) of(s string) []string {
	out := []string{}
	for _, l := range m.lines {
		if strings.HasSuffix(l, " "+s) || strings.Contains(l, " "+s+" ") {
			out = append(out, l)
		}
	}
	return out
}

func openAt(t *testing.T, path string, c *clock) *Queue {
	t.Helper()
	q, err := openRooted(path, c.now, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// A data folder of 0.8.0 with a request to join still waiting, not yet told. It
// stays where it is, and nothing tells of it: no machine waits any more. The
// runner that is quiet is told gone once.
func TestAnOldRequestToJoinIsKeptAndNotTold(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)}
	path := filepath.Join(t.TempDir(), "jobs.db")
	q := openAt(t, path, c)
	if _, err := q.RegisterRunner(DefaultTeam, "quiet", nil, "hash-quiet", &Capabilities{Machine: "con_000000000000000c"}); err != nil {
		t.Fatal(err)
	}
	// As 0.8.0 made it.
	for _, s := range []string{
		`CREATE TABLE logins (id TEXT PRIMARY KEY, team TEXT NOT NULL REFERENCES teams(id), code TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE,
			name TEXT NOT NULL, labels TEXT NOT NULL, capacity INTEGER NOT NULL, caps TEXT, created INTEGER NOT NULL, expires INTEGER NOT NULL,
			state TEXT NOT NULL, runner TEXT, decided INTEGER, asked_due INTEGER, over_due INTEGER, asked INTEGER, actor TEXT NOT NULL DEFAULT '')`,
		`CREATE TRIGGER logins_asked AFTER INSERT ON logins WHEN NEW.state = 'pending' BEGIN UPDATE logins SET asked_due = 1, asked = 1 WHERE id = NEW.id; END`,
		`CREATE TRIGGER logins_over AFTER UPDATE OF state ON logins BEGIN UPDATE logins SET over_due = 2 WHERE id = NEW.id; END`,
		`INSERT INTO logins(id, team, code, token_hash, name, labels, capacity, created, expires, state) VALUES('lgn_0000000000000001', '` + DefaultTeam + `', 'BCDFGHJK', 'h', 'box', '[]', 0, 1, 2, 'pending')`,
	} {
		if _, err := q.db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	q.Close()

	q = openAt(t, path, c)
	t.Cleanup(func() { q.Close() })
	m := &machineTold{t: t}
	c.add(2 * time.Minute)
	for range 2 {
		if _, err := q.MarkGone(); err != nil {
			t.Fatal(err)
		}
		m.settle(q)
	}
	if want := []string{"gone con_000000000000000c"}; !slices.Equal(m.lines, want) {
		t.Errorf("the record: %q, want %q", m.lines, want)
	}
	var n int
	if err := q.db.QueryRow(`SELECT COUNT(*) FROM logins WHERE state = 'pending' AND code = 'BCDFGHJK'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("the old request: %d rows, %v; want it kept as it was", n, err)
	}
}

// A machine told gone, or gone and not told yet, that signs in again is
// back once its new row asks for work, never gone twice in a row: by a
// join and by an enroll, the two paths that take a machine over.
// A first report never takes one over: it is refused while another row holds
// the machine, which stays gone.
func TestTakeOverKeepsTheMachinesAbsence(t *testing.T) {
	const machine = "con_00000000000000ab"
	for _, path := range []string{"joined", "enrolled", "reported"} {
		for _, told := range []bool{true, false} {
			name := path + "/gone told"
			if !told {
				name = path + "/gone not told"
			}
			t.Run(name, func(t *testing.T) {
				q, c := open(t)
				m := &machineTold{t: t}
				old, err := q.RegisterRunner(DefaultTeam, "box", nil, "hash-old", &Capabilities{Machine: machine})
				if err != nil {
					t.Fatal(err)
				}
				c.add(2 * time.Minute)
				if gone, err := q.MarkGone(); err != nil || len(gone) != 1 || gone[0].ID != old.ID {
					t.Fatalf("gone: %v %v", gone, err)
				}
				if told {
					m.settle(q)
				}
				var again Runner
				switch path {
				case "joined":
					again = joinAs(t, q, &Capabilities{Machine: machine})
				case "enrolled":
					if again, err = q.RegisterRunner(DefaultTeam, "box", nil, "hash-new", &Capabilities{Machine: machine}); err != nil {
						t.Fatal(err)
					}
				case "reported":
					if again, err = q.RegisterRunner(DefaultTeam, "box", nil, "hash-new", nil); err != nil {
						t.Fatal(err)
					}
					if _, err := q.NameMachine(again.ID, machine); !errors.Is(err, ErrMachineHeld) {
						t.Fatalf("a first report names a machine another row holds: %v", err)
					}
				}
				for range 3 {
					if err := q.RunnerSeen(again.ID); err != nil {
						t.Fatal(err)
					}
				}
				m.settle(q)
				want := []string{"gone " + machine, "back " + machine}
				switch path {
				case "joined":
					want = []string{"gone " + machine, "enrolled " + machine, "back " + machine}
				case "reported":
					want = want[:1]
				}
				if got := m.of(machine); !slices.Equal(got, want) {
					t.Fatalf("the machine's record: %q, want %q", got, want)
				}
				if path == "reported" {
					return
				}
				// It stops again: gone once more, after its back.
				c.add(2 * time.Minute)
				if _, err := q.MarkGone(); err != nil {
					t.Fatal(err)
				}
				m.settle(q)
				if got := m.of(machine); !slices.Equal(got, append(want, "gone "+machine)) {
					t.Fatalf("after another stop: %q", got)
				}
			})
		}
	}
}

// A connector's row from before 0.5 names the same machine as its runner's
// row and never asks again. The machine is told gone only when its runner is.
func TestOldConnectorIsNoAbsence(t *testing.T) {
	const machine = "con_00000000000000ab"
	q, c := open(t)
	m := &machineTold{t: t}
	twinRunner(t, q, &Capabilities{Role: RoleConnector, Machine: machine})
	rn := capsRunner(t, q, nil, &Capabilities{Machine: machine})
	for _, want := range [][]string{
		{},
		{"gone " + machine},
		{"gone " + machine, "back " + machine},
	} {
		c.add(2 * time.Minute)
		if len(want) != 1 {
			if err := q.RunnerSeen(rn.ID); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := q.MarkGone(); err != nil {
			t.Fatal(err)
		}
		m.settle(q)
		if got := m.of(machine); !slices.Equal(got, want) {
			t.Fatalf("the machine's record: %q, want %q", got, want)
		}
	}
}

// A runner whose enroll named no machine is told enrolled once its first report
// names one.
func TestFirstReportIsToldOnce(t *testing.T) {
	q, _ := open(t)
	m := &machineTold{t: t}
	rn, err := q.RegisterRunner(DefaultTeam, "nameless", nil, "hash-n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if named, err := q.NameMachine(rn.ID, "con_00000000000000cd"); err != nil || !named {
		t.Fatalf("name the machine: %v %v", named, err)
	}
	if _, err := q.NameMachine(rn.ID, "con_00000000000000cd"); err != nil {
		t.Fatal(err)
	}
	m.settle(q)
	if want := []string{"enrolled con_00000000000000cd"}; !slices.Equal(m.lines, want) {
		t.Fatalf("the record: %q, want %q", m.lines, want)
	}
}
