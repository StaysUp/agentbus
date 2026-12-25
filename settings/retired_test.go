package settings

import (
	"encoding/json"
	"slices"
	"testing"
)

// What 0.7.3 stored for a person who had set every value that left the
// settings in 0.7.4, and some that stayed (read off a store 0.7.3 made).
const (
	policy073 = `{"agent_api.apply":true,"context.history_budget":0.3,"forbid":["git push"],"home_files":["~/.aws/config"],` +
		`"limits.max_cost_usd_per_tree":2.5,"limits.max_minutes_per_agent_turn":45,"workspaces.archive_idle_days":7,"workspaces.put_away_after_minutes":20}`
	instructions073 = `{"text":"Be brief in {session}."}`
	rules073        = `{"allow":["*","tool:*"],"ask":[],"forbid":["git push"],"home_files":["~/.aws/config"],` +
		`"limits":{"max_cost_usd_per_tree":2.5,"max_minutes_per_agent_turn":45},"agent_api":{"apply":true},"context":{"history_budget":0.3},` +
		`"workspaces":{"put_away_after_minutes":20,"archive_idle_days":7}}`
	rulesVersion073 = "6989fc6ce49f75d696a438637d823771"
)

// store073 is the settings database of a data folder that ran 0.7.3.
func store073(t *testing.T, dir string) *DB {
	t.Helper()
	d := openTestDB(t, dir)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO settings(name, value, updated) VALUES ('permissions', ?, '2026-12-24T00:00:00Z'), ('instructions', ?, '2026-12-24T00:00:00Z')`, []any{policy073, instructions073}},
		{`INSERT INTO rules(version, policy, kept) VALUES (?, ?, '2026-12-24T00:00:00Z')`, []any{rulesVersion073, rules073}},
		{`INSERT INTO changes(id, time, setting, keys, version) VALUES ('evt_a', '2026-12-24T00:00:00Z', 'permissions', '["limits.max_cost_usd_per_tree"]', 1), ('evt_b', '2026-12-24T00:00:00Z', 'instructions', '["text"]', 2)`, nil},
		{`UPDATE meta SET value = '2' WHERE key = 'version'`, nil},
	} {
		if _, err := d.db.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	d.Close()
	return openTestDB(t, dir)
}

// A store of 0.7.3 that holds every value 0.7.4 no longer knows still opens
// and reads. The values that stayed hold, the retired ones are read past, a
// turn that started under the old rules finds them, and its changes still
// reach the record. The rows stay for the upgrade script, also once another
// key is changed (a PATCH); a PUT of the whole policy writes the row without
// them, so the script reads them first.
func TestStoreOf073IsRead(t *testing.T) {
	d := store073(t, t.TempDir())
	s, err := Read(d)
	if err != nil {
		t.Fatal(err)
	}
	check := func(what string, p Policy) {
		t.Helper()
		after, on := p.PutAwayAfter()
		if !slices.Equal(p.Forbid, []string{"git push"}) || !slices.Equal(p.HomeFiles, []string{"~/.aws/config"}) || !*p.AgentAPI.Apply ||
			p.HistoryBudget() != 0.3 || !on || after.Minutes() != 20 {
			t.Errorf("%s: %+v, want the values that stayed", what, p)
		}
	}
	check("the policy", s.Policy)
	if s.Revision != 2 {
		t.Errorf("settings version %d, want 2", s.Revision)
	}
	kept, found, err := RulesOf(d, rulesVersion073)
	if err != nil || !found {
		t.Fatalf("the rules a running turn took: found %v, %v", found, err)
	}
	check("the kept rules", kept)
	var got []string
	d.SetSink(func(c Change) error { got = append(got, c.Setting); return nil }, nil)
	if !slices.Equal(got, []string{"permissions", "instructions"}) {
		t.Errorf("changes handed to the record: %v", got)
	}
	if _, _, err := d.ChangePolicy(Policy{Ask: []string{"deploy"}}, Any); err != nil {
		t.Fatalf("a change of another key: %v", err)
	}
	var row map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stored(t, d, SettingPermissions)), &row); err != nil {
		t.Fatal(err)
	}
	if string(row["limits.max_cost_usd_per_tree"]) != "2.5" || string(row["limits.max_minutes_per_agent_turn"]) != "45" || string(row["workspaces.archive_idle_days"]) != "7" {
		t.Errorf("the retired values left the store: %v", row)
	}
	if got := stored(t, d, "instructions"); got != instructions073 {
		t.Errorf("the instructions left the store: %s", got)
	}
}

// Settings a 0.7.3 control pinned on an attempt, or sends a runner, are read
// with the retired values left out.
func TestRunnerReadsSettingsOf073(t *testing.T) {
	var rs RunnerSettings
	if err := json.Unmarshal([]byte(`{"permissions":`+rules073+`,"permissions_version":"v","instructions":"Be brief.","instructions_version":"i","settings_version":2,"budget":0.3}`), &rs); err != nil {
		t.Fatal(err)
	}
	if s, err := FromRunner(rs); err != nil || s.Revision != 2 || s.HistoryBudget != 0.3 || !slices.Equal(s.Policy.Forbid, []string{"git push"}) {
		t.Fatalf("%+v %v", s, err)
	}
}
