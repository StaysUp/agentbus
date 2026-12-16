package settings

import (
	"encoding/json"
	"testing"
)

// 0.6.15 step 0: the agents' modes and the mark that the upgrade ran are one
// transaction, and the mark is checked inside it. Of two starts that both
// read "not yet" (each before the other wrote), the second writes nothing:
// it answers false, and the agents keep what the first stored.
func TestGiveAgentModesWritesOnce(t *testing.T) {
	d := openTestDB(t, t.TempDir())
	if given, err := d.AgentModesGiven(); err != nil || given {
		t.Fatalf("a new database says the upgrade ran: %v %v", given, err)
	}
	row := func(mode string) []AgentRow {
		b, _ := json.Marshal(map[string]string{"id": "a_one", "mode": mode})
		return []AgentRow{{ID: "a_one", Data: b}}
	}
	if given, err := d.GiveAgentModes(row(ModeDirect), []string{"a_one.mode"}); err != nil || !given {
		t.Fatalf("the first run: %v %v, want it to write", given, err)
	}
	if given, err := d.AgentModesGiven(); err != nil || !given {
		t.Fatalf("the upgrade is not marked: %v %v", given, err)
	}
	var before int
	if err := d.db.QueryRow(`SELECT COUNT(*) FROM changes`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if given, err := d.GiveAgentModes(row(ModeCopy), []string{"a_one.mode"}); err != nil || given {
		t.Fatalf("a second run: %v %v, want nothing written", given, err)
	}
	rows, err := d.Agents()
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows %v %v", rows, err)
	}
	var a struct{ Mode string }
	if json.Unmarshal(rows[0].Data, &a) != nil || a.Mode != ModeDirect {
		t.Fatalf("a_one after a second run: %s, want direct kept", rows[0].Data)
	}
	var after int
	if err := d.db.QueryRow(`SELECT COUNT(*) FROM changes`).Scan(&after); err != nil || after != before {
		t.Fatalf("a second run stored %d changes (%v)", after-before, err)
	}
}
