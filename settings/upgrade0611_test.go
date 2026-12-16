package settings

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// stepsBefore0611 is how many upgrade steps a 0.6.10 database has written:
// every step before the three count limits retired.
var stepsBefore0611 = slices.IndexFunc(upgradeSteps, func(st upgradeStep) bool { return st.Key == "limits.max_depth" })

// dbOf0610 is a settings database as 0.6.10 left it: imported, every step
// before 0.6.11 written, with overlay as the stored policy and compaction,
// when not empty, as the stored compaction document.
func dbOf0610(t *testing.T, dir, overlay, compaction string) {
	t.Helper()
	if stepsBefore0611 < 0 {
		t.Fatal("no 0.6.11 step")
	}
	d, err := openDB(filepath.Join(dir, DBFile), fixedNow, stepsBefore0611)
	if err != nil {
		t.Fatal(err)
	}
	qs := []string{
		`INSERT INTO meta(key, value) VALUES ('imported', '2026-11-12T00:00:00Z'), ('imported_files', '[]')`,
		`INSERT INTO settings(name, value, updated) VALUES ('permissions', '` + overlay + `', '')`,
	}
	if compaction != "" {
		qs = append(qs, `INSERT INTO settings(name, value, updated) VALUES ('compaction', '`+compaction+`', '')`)
	}
	for _, q := range qs {
		if _, err := d.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	d.Close()
}

// The three count limits retire: a stored value of each leaves the stored
// policy on the first start, named in the change, and the keys the person
// set beside them stay. A second start does nothing.
func TestUpgradeDropsRetiredLimits(t *testing.T) {
	dir := home(t)
	dbOf0610(t, dir, `{"limits.max_depth":5,"limits.max_jobs_per_turn":3,"limits.max_jobs_per_tree":100,"limits.max_cost_usd_per_tree":2,"forbid":["rm"]}`, "")
	d, rep, err := upgrade(dir).Run()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(rep.Removed, ","); got != "limits.max_depth,limits.max_jobs_per_turn,limits.max_jobs_per_tree" {
		t.Fatalf("removed %q", got)
	}
	if s := stored(t, d, SettingPermissions); s != `{"forbid":["rm"],"limits.max_cost_usd_per_tree":2}` {
		t.Fatalf("stored %s", s)
	}
	p, _, err := d.Policy()
	if err != nil || *p.Limits.MaxCostUSDPerTree != 2 || !slices.Equal(p.Forbid, []string{"rm"}) {
		t.Fatalf("policy %+v %v", p, err)
	}
	cs, _, _ := d.Changes()
	if len(cs) != 1 || strings.Join(cs[0].Keys, ",") != "limits.max_depth,limits.max_jobs_per_turn,limits.max_jobs_per_tree" {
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
	// A body from an older client that still holds them is read with them
	// left out.
	if _, err := DecodePolicyChange([]byte(`{"limits":{"max_depth":1,"max_jobs_per_turn":1,"max_jobs_per_tree":1}}`)); err != nil {
		t.Errorf("a body with the retired limits: %v", err)
	}
}

// The history budget moves from the compaction document into the policy:
// a stored 0.25 reads as context.history_budget 0.25 after the step, once.
// The document stays on disk as it was.
func TestUpgradeMovesHistoryBudget(t *testing.T) {
	dir := home(t)
	doc := `{"budget":0.25,"claude":0.6,"gemini":0.5}`
	dbOf0610(t, dir, `{"forbid":["rm"]}`, doc)
	d, rep, err := upgrade(dir).Run()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(rep.Moved, ",") != "context.history_budget" {
		t.Fatalf("moved %v", rep.Moved)
	}
	p, _, err := d.Policy()
	if err != nil || p.HistoryBudget() != 0.25 {
		t.Fatalf("history budget %v %v, want 0.25", p.HistoryBudget(), err)
	}
	if got := BudgetOf(d)(); got != 0.25 {
		t.Fatalf("BudgetOf %v, want 0.25", got)
	}
	if s := stored(t, d, SettingCompaction); s != doc {
		t.Fatalf("the compaction document is now %s, want it as it was", s)
	}
	// The points are not carried over: they changed nothing.
	if s := stored(t, d, SettingPermissions); strings.Contains(s, "claude") || strings.Contains(s, "gemini") {
		t.Fatalf("a point was carried over: %s", s)
	}
	// Once: a budget the person changes after the step is theirs, and a
	// second start does not move the old one back.
	if _, _, err := d.ChangePolicy(Policy{Context: Context{HistoryBudget: fptr(0.5)}}, Any); err != nil {
		t.Fatal(err)
	}
	d.Close()
	d, rep, err = upgrade(dir).Run()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if len(rep.Moved) != 0 {
		t.Fatalf("a second start moved %v", rep.Moved)
	}
	if p, _, _ := d.Policy(); p.HistoryBudget() != 0.5 {
		t.Fatalf("after a second start: %v, want the person's 0.5", p.HistoryBudget())
	}
}

// A budget the person set in the policy is not overwritten by the step, and
// a stored budget the policy would refuse, or a document that cannot be read,
// is not carried over. Nothing is lost: the document stays.
func TestUpgradeHistoryBudgetNeverOverwrites(t *testing.T) {
	for _, tc := range []struct {
		name, overlay, doc string
		want               float64
		moved              bool
	}{
		{"set in the policy", `{"context.history_budget":0.6}`, `{"budget":0.25}`, 0.6, false},
		{"no document", `{}`, ``, DefaultHistoryBudget, false},
		{"no budget in it", `{}`, `{"claude":0.6}`, DefaultHistoryBudget, false},
		{"out of range", `{}`, `{"budget":3}`, DefaultHistoryBudget, false},
		{"not a number", `{}`, `{"budget":"x"}`, DefaultHistoryBudget, false},
		{"not readable", `{}`, `not json`, DefaultHistoryBudget, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := home(t)
			dbOf0610(t, dir, tc.overlay, tc.doc)
			d, rep, err := upgrade(dir).Run()
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if (len(rep.Moved) > 0) != tc.moved {
				t.Fatalf("moved %v", rep.Moved)
			}
			p, _, err := d.Policy()
			if err != nil || p.HistoryBudget() != tc.want {
				t.Fatalf("history budget %v %v, want %v", p.HistoryBudget(), err, tc.want)
			}
			if tc.doc != "" {
				if s := stored(t, d, SettingCompaction); s != tc.doc {
					t.Fatalf("the document is now %s", s)
				}
			}
		})
	}
}

// A database new in this build has every step written: a compaction row put
// there by hand is never read.
func TestNewDBRunsNoBudgetStep(t *testing.T) {
	dir := home(t)
	d, _, err := upgrade(dir).Run()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.db.Exec(`INSERT INTO settings(name, value, updated) VALUES ('compaction', '{"budget":0.25}', '')`); err != nil {
		t.Fatal(err)
	}
	d.Close()
	d, rep, err := upgrade(dir).Run()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if len(rep.Moved) != 0 {
		t.Fatalf("moved %v", rep.Moved)
	}
	if p, _, _ := d.Policy(); p.HistoryBudget() != DefaultHistoryBudget {
		t.Fatalf("history budget %v", p.HistoryBudget())
	}
}

// limits.max_delegated_at_once leaves the policy, and the value the person
// set is kept for the queue (DB.Retired), which carries it onto each
// machine's row. A key never set keeps nothing; a second start keeps the
// first value.
func TestUpgradeKeepsTurnsAtOnceForTheMachines(t *testing.T) {
	dir := home(t)
	dbOf0610(t, dir, `{"limits.max_delegated_at_once":16,"forbid":["rm"]}`, "")
	d, rep, err := upgrade(dir).Run()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(rep.Removed, "limits.max_delegated_at_once") {
		t.Fatalf("removed %v", rep.Removed)
	}
	if s := stored(t, d, SettingPermissions); strings.Contains(s, "max_delegated_at_once") {
		t.Fatalf("stored %s", s)
	}
	v, ok, err := d.Retired("limits.max_delegated_at_once")
	if err != nil || !ok || string(v) != "16" {
		t.Fatalf("kept %q %v %v, want 16", v, ok, err)
	}
	d.Close()
	d, _, err = upgrade(dir).Run()
	if err != nil {
		t.Fatal(err)
	}
	if v, ok, _ := d.Retired("limits.max_delegated_at_once"); !ok || string(v) != "16" {
		t.Fatalf("after a second start: %q %v", v, ok)
	}
	d.Close()

	never := home(t)
	dbOf0610(t, never, `{"forbid":["rm"]}`, "")
	d, _, err = upgrade(never).Run()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, ok, err := d.Retired("limits.max_delegated_at_once"); ok || err != nil {
		t.Fatalf("a key never set kept a value: %v %v", ok, err)
	}
	// A body from an older cockpit that still sends it is read with it left
	// out.
	if _, err := DecodePolicyChange([]byte(`{"limits":{"max_delegated_at_once":4}}`)); err != nil {
		t.Errorf("a body with the retired key: %v", err)
	}
}

// CodeRabbit review 2026-12-03: a data folder from before settings.db, whose
// permissions.toml sets limits.max_delegated_at_once, kept nothing of it: the
// import marks the upgrade steps done, so the Keep step never saw the value,
// and the queue carried the old default of 8 onto every machine. The import
// keeps it as the step does; a file that leaves it out keeps nothing.
func TestImportKeepsTurnsAtOnceFromPermissionsFile(t *testing.T) {
	dir := home(t)
	write(t, filepath.Join(dir, PolicyFile), "forbid = [\"rm\"]\n[limits]\nmax_delegated_at_once = 3\n")
	d, _, err := upgrade(dir).Run()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if v, ok, err := d.Retired("limits.max_delegated_at_once"); err != nil || !ok || string(v) != "3" {
		t.Fatalf("kept %q %v %v, want 3", v, ok, err)
	}
	if s := stored(t, d, SettingPermissions); strings.Contains(s, "max_delegated_at_once") {
		t.Fatalf("stored %s", s)
	}

	none := home(t)
	write(t, filepath.Join(none, PolicyFile), "forbid = [\"rm\"]\n")
	d2, _, err := upgrade(none).Run()
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if _, ok, err := d2.Retired("limits.max_delegated_at_once"); ok || err != nil {
		t.Fatalf("a file that leaves it out kept a value: %v %v", ok, err)
	}
}
