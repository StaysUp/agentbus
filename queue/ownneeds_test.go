package queue

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/needs"
	"github.com/staysup/agentbus/policy"
)

// needOn is a need of a machine's label, as a person writes it on an agent.
var needOn = needs.RunnerNeed{Name: "always-on", How: "Set the label always-on on the server that never sleeps."}

// agentRow is the row of agent id, made from a package that needs from, with own
// as its own needs. Neither may be empty, and from nil is an agent made from none.
func agentRow(t *testing.T, id string, from, own []needs.RunnerNeed) json.RawMessage {
	t.Helper()
	row := map[string]any{"id": id, "name": "Role " + id}
	if from != nil {
		pkg := map[string]any{"package": "test_role", "version": 1}
		if len(from) > 0 {
			pkg["needs"] = from
		}
		row["from"] = pkg
	}
	if len(own) > 0 {
		row["needs"] = own
	}
	data, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func ownNeedingAgent(t *testing.T, q *Queue, id string, from, own []needs.RunnerNeed) {
	t.Helper()
	if _, err := q.AddAgent(id, agentRow(t, id, from, own), policy.Spec{}, agentrow.Change{Keys: []string{id}}); err != nil {
		t.Fatal(err)
	}
}

func editAgent(t *testing.T, q *Queue, id string, from, own []needs.RunnerNeed) {
	t.Helper()
	if err := q.SetAgent(id, agentRow(t, id, from, own), agentrow.Change{Keys: []string{id}}); err != nil {
		t.Fatal(err)
	}
}

// An agent's own needs place its turns as its package's do, by the one rule over
// both lists: all of each must be met on one machine. One with no package
// needs its own alone, and one with neither is taken anywhere, as before.
func TestAnAgentsOwnNeedsPlaceItsTurns(t *testing.T) {
	t.Parallel()
	q, _ := open(t)
	ownNeedingAgent(t, q, "a_own", nil, []needs.RunnerNeed{needOn})
	ownNeedingAgent(t, q, "a_both", []needs.RunnerNeed{needLinux}, []needs.RunnerNeed{needOn})
	ownNeedingAgent(t, q, "a_none", []needs.RunnerNeed{}, nil)
	own, both := turnOfAgent(t, q, "a_own", "claude"), turnOfAgent(t, q, "a_both", "claude")
	mac := enrolled(t, q, machineOf("mac", macID, "darwin", "claude 2"))
	box := enrolled(t, q, machineOf("box", boxID, "linux", "claude 2"))
	if _, err := q.SetLabelBy(DefaultTeam, macID, "always-on", nil, nil); err != nil {
		t.Fatal(err)
	}
	if id := takes(t, q, box); id != "" {
		t.Errorf("the box, with no label always-on, took %s", id)
	}
	if id := takes(t, q, mac); id != own.ID {
		t.Errorf("the labelled mac took %q, want %s, of the agent with its own need alone", id, own.ID)
	}
	if id := takes(t, q, mac); id != "" {
		t.Errorf("the mac, not Linux, took %s", id)
	}
	none := turnOfAgent(t, q, "a_none", "claude")
	if id := takes(t, q, box); id != none.ID {
		t.Errorf("the box took %q, want %s, of the agent with no needs", id, none.ID)
	}
	if _, err := q.SetLabelBy(DefaultTeam, boxID, "always-on", nil, nil); err != nil {
		t.Fatal(err)
	}
	if id := takes(t, q, box); id != both.ID {
		t.Errorf("the labelled box took %q, want %s", id, both.ID)
	}
}

// What the agent needs is one list to every reader: a new turn that no machine
// can run is refused, naming the agent's need and no package for it.
func TestATurnNoMachineHasTheAgentsOwnNeedForIsRefused(t *testing.T) {
	t.Parallel()
	q, _ := open(t)
	ownNeedingAgent(t, q, "a_own", []needs.RunnerNeed{needLinux}, []needs.RunnerNeed{needOn})
	enrolled(t, q, machineOf("box", boxID, "linux", "claude 2"))
	_, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", AgentID: "a_own", AgentName: "Role a_own", AgentBox: "asker", Folder: "/x", Prompt: "hi"}, Links{})
	var unmet *NeedsError
	if !errors.As(err, &unmet) {
		t.Fatalf("a turn no machine has always-on for: %v", err)
	}
	const want = "No machine has always-on, which Role a_own needs. Set the label always-on on a Linux machine that should run it."
	if got := unmet.Named(); got != want {
		t.Errorf("named:\n got %s\nwant %s", got, want)
	}
}

// An edit that adds a need the machine of a session does not have: the turn
// queued there waits and says why, a new one there is refused, and neither goes
// to another machine that has it. Removing the need lets the waiting turn run.
func TestAnEditThatAddsANeedHoldsTheSessionsTurns(t *testing.T) {
	t.Parallel()
	q, _ := open(t)
	ownNeedingAgent(t, q, "a_edit", []needs.RunnerNeed{}, nil)
	box := enrolled(t, q, machineOf("box", boxID, "linux", "claude 2"))
	mac := enrolled(t, q, machineOf("mac", macID, "darwin", "claude 2"))
	if _, err := q.SetLabelBy(DefaultTeam, macID, "always-on", nil, nil); err != nil {
		t.Fatal(err)
	}
	spec := Spec{Harness: "claude", AgentID: "a_edit", AgentName: "Role a_edit", AgentBox: "asker", Machine: boxID, Folder: "/x", Prompt: "hi"}
	queued, _, err := q.Create(DefaultTeam, KindTurn, "", spec, Links{})
	if err != nil {
		t.Fatal(err)
	}
	editAgent(t, q, "a_edit", []needs.RunnerNeed{}, []needs.RunnerNeed{needOn})
	if id := takes(t, q, mac) + takes(t, q, box); id != "" {
		t.Errorf("%s was taken: by the mac, which is not its machine, or the box, which lacks always-on", id)
	}
	placed, err := q.Placements(DefaultTeam, []string{queued.Turn})
	if err != nil {
		t.Fatal(err)
	}
	const waits = "Waits: its agent needs always-on, which box does not have. Set the label always-on on that machine if it should run it."
	if got := placed[queued.Turn].WaitWhy(true, true); got != waits {
		t.Errorf("why it waits:\n got %s\nwant %s", got, waits)
	}
	_, _, err = q.Create(DefaultTeam, KindTurn, "", spec, Links{})
	var unmet *NeedsError
	if !errors.As(err, &unmet) || unmet.Machine() != boxID {
		t.Fatalf("a new turn on the box: %v", err)
	}
	const refused = "Role a_edit cannot run on box: it needs always-on, which box does not have. Set the label always-on on that machine if it should run it."
	if got := unmet.Named(); got != refused {
		t.Errorf("refused:\n got %s\nwant %s", got, refused)
	}
	editAgent(t, q, "a_edit", []needs.RunnerNeed{}, nil)
	if id := takes(t, q, box); id != queued.ID {
		t.Errorf("once the need was removed the box took %q, want %s", id, queued.ID)
	}
}

// A data folder of 0.8.1 has the index of the package's needs alone. It opens,
// loses that one and gets the index of both lists, which a take then uses. An
// agent saved there is held to its package's needs as before, and may get its own.
func TestAnOlderDataFolderGetsTheIndexOfBothLists(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "jobs.db")
	q, err := openRooted(path, nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	needingAgent(t, q, "a_old", needLinux)
	first, second := turnOfAgent(t, q, "a_old", "claude"), turnOfAgent(t, q, "a_old", "claude")
	// As 0.8.1 left it.
	if _, err := q.db.Exec(`DROP INDEX agents_needs;
		CREATE INDEX agents_with_needs ON agents(id, json_extract(data, '$.from.needs')) WHERE json_extract(data, '$.from.needs') IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	q.Close()
	if q, err = openRooted(path, nil, "own_0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	var names []string
	rows, err := q.db.Query(`SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name = 'agents' AND name LIKE 'agents_%needs' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	if err := closeRows(rows); err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, " ") != "agents_needs" {
		t.Errorf("the indexes of needs are %v, want agents_needs alone", names)
	}
	var plan []string
	rows, err = q.db.Query(`EXPLAIN QUERY PLAN SELECT 1 FROM jobs j, ` + agentNeeds)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := closeRows(rows); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(plan, "; "); !strings.Contains(got, "COVERING INDEX agents_needs") {
		t.Errorf("a take reads an agent's row: %s", got)
	}
	mac := enrolled(t, q, machineOf("mac", macID, "darwin", "claude 2"))
	box := enrolled(t, q, machineOf("box", boxID, "linux", "claude 2"))
	if id := takes(t, q, mac); id != "" {
		t.Errorf("the mac took %s, whose agent needs Linux", id)
	}
	if id := takes(t, q, box); id != first.ID {
		t.Errorf("the box took %q, want %s", id, first.ID)
	}
	editAgent(t, q, "a_old", []needs.RunnerNeed{needLinux}, []needs.RunnerNeed{needOn})
	if id := takes(t, q, box); id != "" {
		t.Errorf("the box took %s, whose agent now needs always-on too", id)
	}
	if _, err := q.SetLabelBy(DefaultTeam, boxID, "always-on", nil, nil); err != nil {
		t.Fatal(err)
	}
	if id := takes(t, q, box); id != second.ID {
		t.Errorf("the labelled box took %q, want %s", id, second.ID)
	}
}
