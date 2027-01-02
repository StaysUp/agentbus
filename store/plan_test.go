package store

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

// The latest reading per vendor, subscription and window wins; a window's
// older readings and other kinds are not listed.
func TestPlanUsageLatestPerWindow(t *testing.T) {
	s := newStore(t)
	plan := func(vendor, sub, window string, used float64) event.Event {
		e := ev(event.PlanUsage, "")
		e.Vendor = vendor
		e.Plan = &event.Plan{Subscription: sub, Window: window, UsedPercent: used}
		return e
	}
	mustAppend(t, s, plan("anthropic", "claude", "7d", 10))
	mustAppend(t, s, plan("openai", "codex", "primary", 5))
	mustAppend(t, s, plan("anthropic", "claude", "5h", 40))
	mustAppend(t, s, ev(event.ModelResponded, "s1"))
	mustAppend(t, s, plan("anthropic", "claude", "7d", 12))

	got, err := s.PlanUsage()
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	for _, e := range got {
		seen = append(seen, e.Vendor+"/"+e.Plan.Subscription+"/"+e.Plan.Window)
		if e.Plan.Window == "7d" && e.Plan.UsedPercent != 12 {
			t.Errorf("7d: %v%%, want the latest, 12%%", e.Plan.UsedPercent)
		}
		if e.Seq == 0 {
			t.Errorf("%s: no seq", e.Plan.Window)
		}
	}
	want := []string{"openai/codex/primary", "anthropic/claude/5h", "anthropic/claude/7d"}
	if len(seen) != len(want) {
		t.Fatalf("got %v, want %v", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("got %v, want %v", seen, want)
		}
	}
}

// One account on two runners is one reading, the latest of either; a reading
// with no account key is its runner's, so two runners of an account no tool
// names show apart (PLAN_0_6_11 section 10; review t_bdc2e8b26a83de87 P2).
func TestPlanUsageOneAccountOnTwoRunnersShowsOnce(t *testing.T) {
	s := newStore(t)
	acct := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	plan := func(sub, account, runner string, used float64) event.Event {
		e := ev(event.PlanUsage, "")
		e.Vendor = "anthropic"
		e.Plan = &event.Plan{Subscription: sub, Account: account, Runner: runner, Window: "7d", UsedPercent: used}
		return e
	}
	mustAppend(t, s, plan("claude", acct, "run_a", 10))
	mustAppend(t, s, plan("claude", acct, "run_b", 20))
	mustAppend(t, s, plan("codex", "", "run_a", 30))
	mustAppend(t, s, plan("codex", "", "run_b", 40))
	got, err := s.PlanUsage()
	if err != nil {
		t.Fatal(err)
	}
	var claude, codex []float64
	for _, e := range got {
		switch e.Plan.Subscription {
		case "claude":
			claude = append(claude, e.Plan.UsedPercent)
		case "codex":
			codex = append(codex, e.Plan.UsedPercent)
		}
	}
	if len(claude) != 1 || claude[0] != 20 {
		t.Errorf("claude readings %v, want one, the latest (20)", claude)
	}
	if len(codex) != 2 {
		t.Errorf("codex readings %v, want one per runner", codex)
	}
}

// planUsageBefore is PlanUsage's read before plan_latest (dc9c0ed): every
// plan.usage stored, grouped. The tests hold the kept readings to it.
const planUsageBefore = `SELECT data, beside, MAX(seq) FROM events WHERE kind = 'plan.usage'
	GROUP BY json_extract(data, '$.vendor'), json_extract(data, '$.plan.subscription'),
		json_extract(data, '$.plan.connection'),
		COALESCE(NULLIF(json_extract(data, '$.plan.account'), ''), 'runner:' || COALESCE(json_extract(data, '$.plan.runner'), '')),
		json_extract(data, '$.plan.window')
	ORDER BY MAX(seq)`

// planRows answers query's rows as seq and data, in its order.
func planRows(t *testing.T, s *Store, query string) []string {
	t.Helper()
	rows, err := s.r.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var form eventForm
		var seq int64
		if err := rows.Scan(&form.data, &form.beside, &seq); err != nil {
			t.Fatal(err)
		}
		data, err := form.whole()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%d %s", seq, data))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// samePlanUsage fails unless PlanUsage lists what grouping every reading
// lists, row for row, and says how many readings it lists.
func samePlanUsage(t *testing.T, s *Store) int {
	t.Helper()
	want := planRows(t, s, planUsageBefore)
	if got := planRows(t, s, planUsageSQL); !slices.Equal(got, want) {
		t.Fatalf("kept readings:\n%s\nwant, grouped from every reading:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// PlanUsage leaves out a row it cannot read as a reading (a window that is
	// a number), as it did before.
	evs, err := s.PlanUsage()
	if err != nil {
		t.Fatal(err)
	}
	var got, read []string
	for _, e := range evs {
		got = append(got, fmt.Sprint(e.Seq))
	}
	for _, w := range want {
		seq, data, _ := strings.Cut(w, " ")
		var e event.Event
		if json.Unmarshal([]byte(data), &e) == nil && e.Plan != nil {
			read = append(read, seq)
		}
	}
	if !slices.Equal(got, read) {
		t.Fatalf("PlanUsage lists seqs %v, want %v", got, read)
	}
	return len(want)
}

// planReadings appends readings of every shape a group can take, each group
// several times, between other events: as Append writes them, and as raw
// rows an older binary or another vendor's shape could leave (a part
// missing, empty, or a number), which Append cannot write.
func planReadings(t *testing.T, s *Store, rounds int) {
	t.Helper()
	acct := strings.Repeat("ab", 32)
	raw := []string{
		`{"kind":"plan.usage","vendor":"anthropic","plan":{"subscription":"claude","connection":"","window":"7d","used_percent":%d}}`,
		`{"kind":"plan.usage","vendor":"anthropic","plan":{"subscription":"claude","window":"7d","used_percent":%d}}`,
		`{"kind":"plan.usage","plan":{"subscription":"claude","window":"7d","used_percent":%d}}`,
		`{"kind":"plan.usage","vendor":"openai","plan":{"subscription":"codex","window":7,"used_percent":%d}}`,
		`{"kind":"plan.usage","vendor":"openai","plan":{"subscription":"codex","window":"7","used_percent":%d}}`,
		`{"kind":"plan.usage","vendor":"openai","plan":{"subscription":"codex","account":"","runner":"run_a","window":"primary","used_percent":%d}}`,
	}
	for i := range rounds {
		for _, p := range []event.Plan{
			{Subscription: "claude", Window: "5h"},
			{Subscription: "claude", Window: "7d", Connection: "2026-11-01T00:00:00Z"},
			{Subscription: "claude", Window: "7d", Account: acct, Runner: "run_a"},
			{Subscription: "claude", Window: "7d", Account: acct, Runner: "run_b"},
			{Subscription: "codex", Window: "primary", Runner: "run_a"},
			{Subscription: "codex", Window: "primary", Runner: "run_b"},
			{Subscription: "codex", Window: "secondary"},
		} {
			e := ev(event.PlanUsage, "")
			e.Vendor = "anthropic"
			if p.Subscription == "codex" {
				e.Vendor = "openai"
			}
			p.UsedPercent = float64(i)
			e.Plan = &p
			mustAppend(t, s, e)
			mustAppend(t, s, ev(event.ModelResponded, "s1"))
		}
		for _, r := range raw {
			s.mu.Lock()
			s.last++
			_, err := s.w.Exec(`INSERT INTO events(seq, session, turn, kind, time, client, data) VALUES(?, '', '', 'plan.usage', 0, '', ?)`,
				s.last, fmt.Sprintf(r, i))
			s.notify()
			s.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
		}
	}
}

// The kept readings list what grouping every plan.usage listed, on the same
// record: each group's latest, in the record's order, the same data.
func TestPlanUsageSameAsGroupingEveryReading(t *testing.T) {
	s := newStore(t)
	planReadings(t, s, 3)
	if n := samePlanUsage(t, s); n != 11 {
		t.Fatalf("%d readings listed, want 11 groups (the raw run_a reading is in the typed one's group)", n)
	}
}

// A record from before plan_latest, or one whose plan_latest was lost, gets
// it on its next open, made from the record; readings after it are kept as
// they are appended.
func TestPlanUsageKeptFromAnOlderRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	planReadings(t, s, 2)
	// The record as a binary from before plan_latest left it, with readings
	// it appended after.
	if _, err := s.w.Exec(`DROP TRIGGER plan_latest_on_insert; DROP TABLE plan_latest; DELETE FROM meta WHERE key = 'plan_latest'`); err != nil {
		t.Fatal(err)
	}
	planReadings(t, s, 1)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open(t, path)
	samePlanUsage(t, s)
	planReadings(t, s, 1)
	samePlanUsage(t, s)
}

// PlanUsage reads one row of plan_latest per reading and each reading's event
// by its seq: no read of every plan.usage, no grouping.
func TestPlanUsageReadsOnlyTheLatest(t *testing.T) {
	s := newStore(t)
	all := strings.Join(planOf(t, s, planUsageSQL), " | ")
	if want := "SEARCH e USING INTEGER PRIMARY KEY (rowid=?)"; !strings.Contains(all, want) || strings.Contains(all, "events_kind") || strings.Contains(all, "GROUP BY") {
		t.Fatalf("plan %q, want plan_latest read whole and each event by its seq", all)
	}
}
