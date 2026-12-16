package settings

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// stepsBefore0612 is how many upgrade steps a 0.6.11 database has written:
// every step before the isolation setting retired.
var stepsBefore0612 = slices.IndexFunc(upgradeSteps, func(st upgradeStep) bool { return st.Key == "isolation" })

// dbOf0611 is a settings database as 0.6.11 left it: imported, every step
// before 0.6.12 written, with overlay as the stored policy.
func dbOf0611(t *testing.T, dir, overlay string) {
	t.Helper()
	if stepsBefore0612 < 0 {
		t.Fatal("no 0.6.12 step")
	}
	d, err := openDB(filepath.Join(dir, DBFile), fixedNow, stepsBefore0612)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO meta(key, value) VALUES ('imported', '2026-11-12T00:00:00Z'), ('imported_files', '[]')`,
		`INSERT INTO settings(name, value, updated) VALUES ('permissions', '` + overlay + `', '')`,
	} {
		if _, err := d.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	d.Close()
}

// The isolation setting retires: a stored value, whichever it was, leaves the
// stored policy on the first start, named in the change, and every other key
// the person set stays exactly as stored. A second start does nothing.
func TestUpgradeDropsIsolation(t *testing.T) {
	for _, v := range []string{"auto", "copy", "overlay", "git", "none"} {
		t.Run(v, func(t *testing.T) {
			dir := home(t)
			dbOf0611(t, dir, `{"allow":["go test"],"forbid":["rm"],"home_files":["~/.aws/config"],"isolation":"`+v+`","limits.max_cost_usd_per_tree":2}`)
			d, rep, err := upgrade(dir).Run()
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(rep.Removed, ","); got != "isolation" {
				t.Fatalf("removed %q", got)
			}
			if s := stored(t, d, SettingPermissions); s != `{"allow":["go test"],"forbid":["rm"],"home_files":["~/.aws/config"],"limits.max_cost_usd_per_tree":2}` {
				t.Fatalf("stored %s", s)
			}
			cs, _, _ := d.Changes()
			if len(cs) != 1 || strings.Join(cs[0].Keys, ",") != "isolation" {
				t.Fatalf("changes %+v", cs)
			}
			d.Close()
			d, rep, err = upgrade(dir).Run()
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if len(rep.Removed)+len(rep.Moved)+len(rep.Kept) != 0 {
				t.Fatalf("a second start did %+v", rep)
			}
		})
	}
}

// A stored policy without the key is left as it is: the step writes nothing
// and records no change.
func TestUpgradeIsolationStepLeavesOthers(t *testing.T) {
	dir := home(t)
	dbOf0611(t, dir, `{"forbid":["rm"]}`)
	d, rep, err := upgrade(dir).Run()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if len(rep.Removed)+len(rep.Moved)+len(rep.Kept) != 0 {
		t.Fatalf("the step did %+v", rep)
	}
	if s := stored(t, d, SettingPermissions); s != `{"forbid":["rm"]}` {
		t.Fatalf("stored %s", s)
	}
	if cs, _, _ := d.Changes(); len(cs) != 0 {
		t.Fatalf("changes %+v", cs)
	}
}
