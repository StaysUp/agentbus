package settings

import (
	"encoding/json"
	"testing"
	"time"
)

// [workspaces] archive_idle_days: off by default, 0 is off, a number of days
// turns it on, and a policy sent without it leaves it off.
func TestArchiveIdleIsOffUnlessSet(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want time.Duration
	}{
		"nothing set":  {`{}`, 0},
		"another key":  {`{"workspaces":{"put_away_after_minutes":5}}`, 0},
		"0":            {`{"workspaces":{"archive_idle_days":0}}`, 0},
		"7":            {`{"workspaces":{"archive_idle_days":7}}`, 7 * 24 * time.Hour},
		"the longest":  {`{"workspaces":{"archive_idle_days":36500}}`, 36500 * 24 * time.Hour},
		"an unset key": {`{"workspaces":{"archive_idle_days":null}}`, 0},
	} {
		p, err := DecodePolicy([]byte(tc.body))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if d, on := p.ArchiveIdle(); d != tc.want || on != (tc.want > 0) {
			t.Errorf("%s: %v %v, want %v", name, d, on, tc.want)
		}
	}
	if _, on := (Policy{}).ArchiveIdle(); on {
		t.Error("a policy not filled reads as on")
	}
}

// What the person stored stays: a 0 and a number each keep their row when
// another key changes and when the database is opened again. A policy stored
// without the key is off, and no change writes a value the person did not
// send.
func TestStoredArchiveIdleIsKept(t *testing.T) {
	const key = "workspaces.archive_idle_days"
	for name, tc := range map[string]struct {
		set  *int
		row  string
		want time.Duration
	}{
		"not named": {nil, "", 0},
		"0":         {ptr(0), "0", 0},
		"7":         {ptr(7), "7", 7 * 24 * time.Hour},
		"30":        {ptr(30), "30", 30 * 24 * time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			d := openTestDB(t, dir)
			if tc.set != nil {
				if _, _, err := d.ChangePolicy(Policy{Workspaces: Workspaces{ArchiveIdleDays: tc.set}}, Any); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, err := d.ChangePolicy(Policy{Workspaces: Workspaces{PutAwayAfterMinutes: ptr(45)}}, Any); err != nil {
				t.Fatal(err)
			}
			d.Close()
			d = openTestDB(t, dir)
			var row map[string]json.RawMessage
			if err := json.Unmarshal([]byte(stored(t, d, SettingPermissions)), &row); err != nil {
				t.Fatal(err)
			}
			if got := string(row[key]); got != tc.row {
				t.Errorf("stored %q, want %q", got, tc.row)
			}
			p, _, err := d.Policy()
			if err != nil {
				t.Fatal(err)
			}
			if got, on := p.ArchiveIdle(); got != tc.want || on != (tc.want > 0) {
				t.Errorf("reads as %v %v, want %v", got, on, tc.want)
			}
		})
	}
}

func ptr(n int) *int { return &n }
