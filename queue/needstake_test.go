package queue

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/needs"
	"github.com/staysup/agentbus/policy"
)

// The function the take calls is on the writer and on every reader, and still
// after the queue is opened again.
func TestTheNeedsFunctionIsOnEveryConnection(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "jobs.db")
	for _, when := range []string{"made", "opened again"} {
		q, err := openRooted(path, nil, "own_0123456789abcdef")
		if err != nil {
			t.Fatal(err)
		}
		ask := func(c interface {
			QueryRow(string, ...any) *sql.Row
		}, goos string) (got bool) {
			t.Helper()
			if err := c.QueryRow(`SELECT agentbus_needs('[{"os":"linux"}]', NULL, 'claude', ?, '[{"name":"claude","installed":true}]', '[]', '[]', 1, 0, NULL, 1)`, goos).Scan(&got); err != nil {
				t.Fatalf("%s: %v", when, err)
			}
			return got
		}
		if !ask(q.db, "linux") || ask(q.db, "darwin") {
			t.Errorf("%s: the writer answers wrong", when)
		}
		var held []*sql.Tx // each holds a connection of its own
		for i := range 4 {
			tx, err := q.rd.Begin()
			if err != nil {
				t.Fatal(err)
			}
			held = append(held, tx)
			if !ask(tx, "linux") || ask(tx, "darwin") {
				t.Errorf("%s: reader %d answers wrong", when, i)
			}
		}
		for _, tx := range held {
			tx.Rollback()
		}
		if err := q.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// needingAgent saves an agent whose package needed list.
func needingAgent(t *testing.T, q *Queue, id string, list ...needs.RunnerNeed) {
	t.Helper()
	from := map[string]any{"package": "test_role", "version": 1}
	if len(list) > 0 {
		from["needs"] = list
	}
	data, err := json.Marshal(map[string]any{"id": id, "name": "Role", "from": from})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.AddAgent(id, data, policy.Spec{}, agentrow.Change{Keys: []string{id}}); err != nil {
		t.Fatal(err)
	}
}

func turnOfAgent(t *testing.T, q *Queue, agent, on string) Job {
	t.Helper()
	j, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: on, AgentID: ids.AgentID(agent), AgentBox: "asker", Folder: "/x", Prompt: "hi"}, Links{})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func enrolled(t *testing.T, q *Queue, r Runner) Runner {
	t.Helper()
	r.Caps.Wall = testWall()
	got, err := q.RegisterRunner(DefaultTeam, r.Name, r.Labels, HashToken(r.ID), r.Caps)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// A turn of an agent with needs is taken only where they are met, though it was
// queued first, and one of an agent with none is taken by whoever asks, as
// before. A machine that comes to meet them takes it.
func TestATurnRunsOnlyWhereItsNeedsAreMet(t *testing.T) {
	t.Parallel()
	q, c := open(t)
	needingAgent(t, q, "a_needs", needLinux, needClaude)
	needingAgent(t, q, "a_older") // from a package, saved before it kept needs
	needy := turnOfAgent(t, q, "a_needs", "claude")
	c.add(time.Second)
	older, hand := turnOfAgent(t, q, "a_older", "claude"), turnOfAgent(t, q, "claude", "claude")
	mac := enrolled(t, q, machineOf("mac", macID, "darwin", "claude 2.1.400"))
	box := enrolled(t, q, machineOf("box", boxID, "linux", "claude 2.1.353"))
	got := map[string]bool{takes(t, q, mac): true, takes(t, q, mac): true}
	if !got[older.ID] || !got[hand.ID] {
		t.Errorf("the mac took %v, want the two with no needs, %s and %s", got, older.ID, hand.ID)
	}
	for range 2 { // in the take's transaction, and from the readers (takeIdle)
		if id := takes(t, q, mac) + takes(t, q, box); id != "" {
			t.Errorf("%s was taken where its needs are not met", id)
		}
	}
	if _, err := q.SetLabelBy(DefaultTeam, boxID, "claude@2.1.358", nil, nil); err != nil {
		t.Fatal(err)
	}
	if id := takes(t, q, box); id != needy.ID {
		t.Errorf("the box took %q, want %s", id, needy.ID)
	}
}

// The two harness rules never each hold a turn from the machine the other
// wants: a turn whose machine by its needs has its harness by a label alone is
// taken there, though another machine's runner found it.
func TestNeedsAlonePlaceATurnsHarness(t *testing.T) {
	t.Parallel()
	q, _ := open(t)
	needingAgent(t, q, "a_needs", needLinux)
	needy := turnOfAgent(t, q, "a_needs", "codex")
	mac := enrolled(t, q, machineOf("mac", macID, "darwin", "codex 1"))
	box := enrolled(t, q, labelled(machineOf("box", boxID, "linux", "claude 2")))
	if id := takes(t, q, mac) + takes(t, q, box); id != "" {
		t.Fatalf("%s was taken with no codex on Linux", id)
	}
	if _, err := q.SetLabelBy(DefaultTeam, boxID, "codex", nil, nil); err != nil {
		t.Fatal(err)
	}
	if id := takes(t, q, mac); id != "" {
		t.Errorf("the mac took %s", id)
	}
	if id := takes(t, q, box); id != needy.ID {
		t.Errorf("the box took %q, want %s", id, needy.ID)
	}
}

// An agent whose package needs one harness, changed to another, still runs only
// where the other is.
func TestAChangedHarnessIsStillNeeded(t *testing.T) {
	t.Parallel()
	q, _ := open(t)
	needingAgent(t, q, "a_changed", needs.RunnerNeed{Name: "codex", How: "Install codex."})
	job := turnOfAgent(t, q, "a_changed", "claude")
	without := enrolled(t, q, machineOf("mac", macID, "darwin", "codex 1"))
	with := enrolled(t, q, machineOf("box", boxID, "linux", "claude 2"))
	if id := takes(t, q, without); id != "" {
		t.Errorf("a machine with no claude took %s", id)
	}
	if id := takes(t, q, with); id != job.ID {
		t.Errorf("the machine with claude took %q, want %s", id, job.ID)
	}
}

// A take reads the report as it stands: one that is stale does not say what is
// installed now, and a word this package did not write meets nothing.
func TestHasNeedsReadsTheReportAsItStands(t *testing.T) {
	t.Parallel()
	clis, _ := json.Marshal([]harness.Report{{Name: "claude", Installed: true, Version: "2.1.400"}})
	now := nanos(needClock)
	old := nanos(needClock.Add(-24 * time.Hour))
	claude, linux := `[{"name":"claude","version":">=2.1.358"}]`, `[{"os":"linux"}]`
	for _, c := range []struct {
		name                    string
		list, own, clis, labels any
		reported, protocol      any
		want                    bool
	}{
		{"now", claude, nil, string(clis), "[]", now, nil, true},
		{"from its enroll, no report yet", claude, nil, string(clis), "[]", nil, nil, true},
		{"stale", claude, nil, string(clis), "[]", old, nil, false},
		{"stale, with a label", claude, nil, string(clis), `["claude@3"]`, old, nil, true},
		{"refused by protocol", claude, nil, string(clis), "[]", now, now, false},
		{"no probe yet", claude, nil, nil, "[]", now, nil, false},
		{"no harness for a system's need", linux, nil, `[{"name":"codex","installed":true}]`, "[]", now, nil, false},
		{"no list", `{"os":"linux"}`, nil, string(clis), "[]", now, nil, false},
		{"its own need, met by a label", nil, `[{"name":"always_on","how":"h"}]`, string(clis), `["always_on"]`, now, nil, true},
		{"its own need, not met", nil, `[{"name":"always_on","how":"h"}]`, string(clis), "[]", now, nil, false},
		{"its package's met, its own not", claude, `[{"os":"darwin","how":"h"}]`, string(clis), "[]", now, nil, false},
		{"its own not a list", claude, `{"os":"linux"}`, string(clis), "[]", now, nil, false},
	} {
		if got := hasNeeds([]driver.Value{c.list, c.own, "claude", "linux", c.clis, c.labels, "[]", c.reported, int64(0), c.protocol, now}); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// A turn no machine can run is refused as it is asked for, and leaves nothing:
// not a job, and not its key, which makes the turn once a machine has what was
// missing. That key then answers the same turn, whatever the machine lost since.
func TestATurnNoMachineCanRunIsRefused(t *testing.T) {
	t.Parallel()
	q, _ := open(t)
	needingAgent(t, q, "a_needs", needBrowser)
	enrolled(t, q, machineOf("box", boxID, "linux", "claude 2"))
	spec := Spec{Harness: "claude", AgentID: "a_needs", AgentBox: "asker", Folder: "/x", Prompt: "hi"}
	ask := func() (Job, bool, error) { return q.Create(DefaultTeam, KindTurn, "k", spec, Links{}) }
	jobsNow := func() (n int) {
		t.Helper()
		if err := q.db.QueryRow(`SELECT COUNT(*) FROM jobs`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	_, _, err := ask()
	var unmet *NeedsError
	if why, code := Refused(err); !errors.As(err, &unmet) || unmet.Agent() != "a_needs" || code != 409 || why != unmet.Error() || jobsNow() != 0 {
		t.Fatalf("refused: %v, %d jobs", err, jobsNow())
	}
	if _, err := q.SetLabelBy(DefaultTeam, boxID, "browseros@1.2", nil, nil); err != nil {
		t.Fatal(err)
	}
	made, created, err := ask()
	if err != nil || !created {
		t.Fatalf("asked again with it there: %v %v", created, err)
	}
	if _, err := q.RemoveLabelBy(DefaultTeam, boxID, "browseros@1.2", nil, nil); err != nil {
		t.Fatal(err)
	}
	if again, created, err := ask(); err != nil || created || again.ID != made.ID {
		t.Errorf("the key again: %s %v %v, want %s", again.ID, created, err, made.ID)
	}
	// Queued before the label went, it waits: needs never end a turn.
	if j := get(t, q, made.ID); j.State != Queued {
		t.Errorf("the queued turn is %s", j.State)
	}
}

// What AgentBus itself puts in a session has nobody to refuse it to: a delivered
// result, and the turn that goes on with one whose vendor could not be reached,
// are queued and wait for the machine to have what is missing.
func TestAResultAndAContinueWaitForTheirNeeds(t *testing.T) {
	t.Parallel()
	q, c := open(t)
	needingAgent(t, q, "a_needs", needBrowser)
	box := enrolled(t, q, machineOf("box", boxID, "linux", "claude 2"))
	label := func(set bool) {
		t.Helper()
		do := q.RemoveLabelBy
		if set {
			do = q.SetLabelBy
		}
		if _, err := do(DefaultTeam, boxID, "browseros", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	label(true)
	work := turnOfAgent(t, q, "a_needs", "claude")
	_, a, ok, err := q.Take(box.ID, lease, LaneInteractive)
	if err != nil || !ok {
		t.Fatalf("take: %v %v", ok, err)
	}
	label(false)
	if _, err := q.End(box.ID, a.ID, a.Number, firstEnd(work, Finish{Status: Failed, Reason: ReasonAgent, Unreached: true})); err != nil {
		t.Fatal(err)
	}
	if j := get(t, q, work.ID); j.Reason != ReasonContinued {
		t.Fatalf("the failed turn: %s %q, want it continued", j.State, j.Reason)
	}
	result, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", AgentID: "a_needs", AgentBox: "asker", Folder: "/x", Prompt: "the result"},
		Links{ResultOf: &ResultOf{Job: work.ID, Turn: work.Turn}})
	if err != nil {
		t.Fatalf("a result: %v, want it queued", err)
	}
	c.add(time.Hour)
	if _, err := q.RunnerBeat(box.ID, Beat{Generation: 1, Report: box.Caps, Probed: true}); err != nil {
		t.Fatal(err)
	}
	if id := takes(t, q, box); id != "" {
		t.Errorf("%s was taken with nothing there", id)
	}
	placed, err := q.Placements(DefaultTeam, []string{result.Turn})
	if err != nil || placed[result.Turn].WaitWhy(false, true) == "" {
		t.Errorf("the result says no reason: %+v %v", placed, err)
	}
	label(true)
	got := map[string]bool{takes(t, q, box): true, takes(t, q, box): true}
	if len(got) != 2 || got[""] || !got[result.ID] {
		t.Errorf("taken once it is there: %v, want the result and the continue", got)
	}
}
