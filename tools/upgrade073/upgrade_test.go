package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// fixture names what the 0.7.1 folder holds (testdata/makefixture.go.txt).
type fixture struct {
	Agents, Sessions, Keys map[string]string
	On, Waiting            string
}

// folder071 is a data folder agentbus 0.7.1 wrote: agents of the three modes,
// one of them removed, a default agent never changed and one removed, keys made
// by keys and by turns, one revoked with a key below it, a cockpit sign-in, a
// turn that waits and a live on.
func folder071(t *testing.T) (string, fixture) {
	t.Helper()
	home := t.TempDir()
	f, err := os.Open("testdata/v071.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var fx fixture
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return home, fx
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		if h.Name == "fixture.json" {
			if err := json.Unmarshal(b, &fx); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(filepath.Join(home, filepath.Base(h.Name)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// change runs statements on jobs.db, to shape a folder.
func change(t *testing.T, home string, stmts ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(home, "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(s, err)
		}
	}
}

// dump is everything database file holds: its schema and every row.
func dump(t *testing.T, file string) string {
	t.Helper()
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var b strings.Builder
	query := func(q string) (first []string) {
		rows, err := db.Query(q)
		if err != nil {
			t.Fatal(q, err)
		}
		defer rows.Close()
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			for i := range vals {
				vals[i] = new(any)
			}
			if err := rows.Scan(vals...); err != nil {
				t.Fatal(err)
			}
			for i, v := range vals {
				fmt.Fprintf(&b, "%v|", *v.(*any))
				if i == 0 {
					first = append(first, fmt.Sprint(*v.(*any)))
				}
			}
			b.WriteByte('\n')
		}
		return first
	}
	for _, table := range query(`SELECT name, sql FROM sqlite_master WHERE type = 'table' ORDER BY name`) {
		query(`SELECT * FROM "` + table + `" ORDER BY 1, 2`)
	}
	return b.String()
}

func openQueue(t *testing.T, home string) *queue.Queue {
	t.Helper()
	q, err := queue.Open(filepath.Join(home, "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	return q
}

func upgraded(t *testing.T, home string) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(home, &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// The upgrade keeps every agent as it was and gives each a key of its own, keeps
// each key below the key that made it and working as it did, and keeps ended what
// had ended. This build refuses the folder before it, and reads it after.
func TestUpgradeKeepsAgentsAndKeys(t *testing.T) {
	t.Parallel()
	home, fx := folder071(t)
	path := filepath.Join(home, "jobs.db")
	if _, err := queue.Open(path, nil, "own_0123456789abcdef"); !errors.Is(err, queue.ErrNotUpgraded) {
		t.Fatalf("this build on the older folder: %v, want ErrNotUpgraded", err)
	}
	before := dump(t, path)
	said := upgraded(t, home)
	copies, _ := filepath.Glob(path + ".before-*")
	if len(copies) != 1 || dump(t, copies[0]) != before {
		t.Errorf("the copy beside jobs.db: %v, want one that holds what it held", copies)
	}

	q := openQueue(t, home)
	keys := map[string]queue.Key{}
	list, err := q.Keys(queue.DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	root := ""
	for _, k := range list {
		keys[k.ID] = k
		if k.MadeBy == "" {
			root += k.Name
		}
	}
	if root != "first key" {
		t.Errorf("the keys made by none: %q, want the first key alone", root)
	}
	saved, err := agents.Open(q, event.Owner{Kind: event.OwnerPerson, ID: "own_0123456789abcdef"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	modes := map[string]string{}
	for _, a := range saved.List() {
		modes[a.Name] = a.Mode
		if k := keys[a.KeyID]; k.Agent != a.ID || keys[k.MadeBy].Name != "first key" {
			t.Errorf("%s's key %+v, want its own, made by the root", a.Name, k)
		}
		if a.Owner.ID == "" || a.Home != agents.HomePerson || a.Created.IsZero() {
			t.Errorf("%s: owner %q home %q created %v", a.Name, a.Owner.ID, a.Home, a.Created)
		}
	}
	if len(modes) != 4 || modes["Lead"] != "direct" || modes["Builder"] != "copy" || modes["Boxed"] != "sandbox" || modes["Codex"] != "copy" {
		t.Errorf("agents after the upgrade: %v", modes)
	}
	for _, id := range []string{fx.Agents["Gone"], "agy"} {
		if _, err := saved.Resolve(ids.AgentID(id)); !errors.Is(err, agents.ErrRemoved) {
			t.Errorf("the removed agent %s: %v, want removed", id, err)
		}
	}
	// A harness the folder started without an agent for still runs by name.
	if a, err := saved.Resolve("claude"); err != nil || a.ID != "" || a.Harness != "claude" {
		t.Errorf("claude by name: %+v %v", a, err)
	}
	byName := map[string]queue.Key{}
	for _, k := range list {
		byName[k.Name] = k
	}
	for n, maker := range map[string]string{"script": "first key", "child": "script", "made by Gone": "first key", "cockpit, Dec 24": "first key"} {
		if k, ok := byName[n]; !ok || keys[k.MadeBy].Name != maker {
			t.Errorf("key %q: %+v listed %v, want it to work below %q", n, k, ok, maker)
		}
	}
	// A key whose maker was removed is named, so the person can revoke it.
	if gone := byName["made by Gone"]; !strings.Contains(said, "Key "+gone.ID+" (made by Gone) was made by an agent that is no longer here") || !strings.Contains(said, "Revoke it") || strings.Count(said, "no longer here") != 1 {
		t.Errorf("the program says:\n%s\nwant it to name %s alone as one to revoke", said, gone.ID)
	}
	if k := byName["made by Lead"]; keys[k.MadeBy].Agent != ids.AgentID(fx.Agents["Lead"]) {
		t.Errorf("the key Lead's turn made is made by %+v, want Lead's key", keys[k.MadeBy])
	}
	for _, n := range []string{"leaked", "below leaked"} {
		if err := q.Live(queue.DefaultTeam, fx.Keys[n]); !errors.Is(err, queue.ErrTreeRevoked) {
			t.Errorf("key %q, ended before the upgrade: %v, want it ended", n, err)
		}
	}
	j, err := q.JobByTurn(queue.DefaultTeam, fx.Waiting)
	if err != nil || j.State != queue.Queued || keys[j.Spec.AgentKey].Agent != ids.AgentID(fx.Agents["Lead"]) || j.Links.KeyID != fx.Keys["script"] {
		t.Errorf("the waiting turn: %s, keys %q and %q (%v), want script's and Lead's", j.State, j.Links.KeyID, j.Spec.AgentKey, err)
	}
	// Revoking a key still ends the ones it made, and no other.
	if _, err := q.RevokeKey(queue.DefaultTeam, fx.Keys["script"], time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := q.Live(queue.DefaultTeam, fx.Keys["child"]); !errors.Is(err, queue.ErrTreeRevoked) {
		t.Errorf("child after its maker's revoke: %v, want ended", err)
	}
	if err := q.Live(queue.DefaultTeam, byName["made by Gone"].ID); err != nil {
		t.Errorf("a key beside it: %v", err)
	}
	if ons, err := q.ListOns(queue.DefaultTeam); err != nil || len(ons) != 4 || ons[3].ID != fx.On { // control's own three first
		t.Errorf("ons: %+v %v", ons, err)
	}
}

// A second run says so and changes nothing, nor does it make another copy.
func TestASecondRunChangesNothing(t *testing.T) {
	t.Parallel()
	home, _ := folder071(t)
	upgraded(t, home)
	path := filepath.Join(home, "jobs.db")
	once := dump(t, path)
	files, _ := os.ReadDir(home)
	if out := upgraded(t, home); !strings.Contains(out, "Nothing was changed") {
		t.Errorf("the second run says %q", out)
	}
	again, _ := os.ReadDir(home)
	if dump(t, path) != once || len(files) != len(again) {
		t.Error("the second run changed the folder")
	}
}

// Stopped before any one of its writes, the upgrade leaves jobs.db as it was,
// so no agent is ever without a key, and the next run does all of it.
func TestAStopBetweenAnyTwoWrites(t *testing.T) {
	t.Parallel()
	home, _ := folder071(t)
	path := filepath.Join(home, "jobs.db")
	before := dump(t, path)
	stops := 0
	for at := 1; ; at++ {
		u := &upgrade{home: home, out: io.Discard, stopAt: at, clock: clock.Now}
		err := u.run()
		if err == nil {
			break
		}
		if !errors.Is(err, errStopped) {
			t.Fatalf("stopped before write %d: %v", at, err)
		}
		stops++
		if dump(t, path) != before {
			t.Fatalf("stopped before write %d: jobs.db changed", at)
		}
	}
	if stops < 30 {
		t.Errorf("%d stops, want one before each write", stops)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var without int
	if err := db.QueryRow(`SELECT COUNT(*) FROM agents a LEFT JOIN api_keys k ON k.id = a.key AND k.agent = a.id WHERE k.id IS NULL`).Scan(&without); err != nil || without != 0 {
		t.Errorf("%d agents without a key (%v)", without, err)
	}
	openQueue(t, home)
}

// While agentbus holds the folder, the upgrade refuses and changes nothing.
func TestRefusesWhileTheServiceRuns(t *testing.T) {
	t.Parallel()
	home, _ := folder071(t)
	lock, err := os.OpenFile(filepath.Join(home, "events.db.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	before := dump(t, filepath.Join(home, "jobs.db"))
	files, _ := os.ReadDir(home)
	if err := run(home, io.Discard); err == nil || !strings.Contains(err.Error(), "agentbus is running") {
		t.Fatalf("with the service running: %v", err)
	}
	after, _ := os.ReadDir(home)
	if dump(t, filepath.Join(home, "jobs.db")) != before || len(after) != len(files) {
		t.Error("a refused upgrade changed the folder")
	}
}

// The root is the first key that still works and is no cockpit sign-in: a
// revoked one would end every agent, and a sign-in is evicted later. With none
// left, a root with no value is made, and the sign-in goes on working.
func TestTheRootIsAKeyThatWorks(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		stmts []string
		root  string
	}{
		{"the first key revoked", []string{
			`UPDATE api_keys SET revoked = created + 1 WHERE name = 'first key'`,
			`UPDATE api_keys SET made_by = NULL WHERE name IN ('script', 'cockpit, Dec 24')`}, "script"},
		{"only a sign-in left", []string{
			`UPDATE api_keys SET revoked = created + 1 WHERE signin = 0`,
			`UPDATE api_keys SET made_by = NULL WHERE signin = 1`}, "root key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			home, _ := folder071(t)
			change(t, home, c.stmts...)
			upgraded(t, home)
			q := openQueue(t, home)
			list, err := q.Keys(queue.DefaultTeam)
			if err != nil {
				t.Fatal(err)
			}
			root, signIn, own := "", false, 0
			for _, k := range list {
				if k.MadeBy == "" {
					root = k.Name
				}
				signIn = signIn || strings.HasPrefix(k.Name, "cockpit")
				if k.Agent != "" {
					own++
				}
			}
			if root != c.root || !signIn || own < 6 {
				t.Errorf("root %q, the sign-in works %v, %d agents' keys work; want root %q, and all of them", root, signIn, own, c.root)
			}
		})
	}
}

// A folder older than 0.7.1 is refused with what to do first.
func TestRefusesAnOlderFolder(t *testing.T) {
	t.Parallel()
	home, _ := folder071(t)
	change(t, home, `DROP INDEX IF EXISTS api_keys_made_by`, `ALTER TABLE api_keys DROP COLUMN made_by`)
	if err := run(home, io.Discard); err == nil || !strings.Contains(err.Error(), "start 0.7.1 or 0.7.2 on it once") {
		t.Fatalf("an older folder: %v", err)
	}
}

// The record is owed each key the upgrade made. No key's end is told: a removed
// agent's ended with it, long before. What had been recorded, the keys from
// before, is not told again.
func TestTheRecordIsOwedWhatTheUpgradeMade(t *testing.T) {
	t.Parallel()
	home, _ := folder071(t)
	upgraded(t, home)
	q := openQueue(t, home)
	made, ended := map[string]bool{}, map[string]bool{}
	if _, err := q.SettleDue(100, func(d queue.Due) error {
		switch d.What {
		case queue.DueKeyMade:
			made[string(d.APIKey.Agent)] = true
		case queue.DueKeyRevoked:
			ended[string(d.APIKey.Agent)] = true
		}
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := q.Agents()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if !made[r.ID] {
			t.Errorf("the making of %s's key is not told", r.ID)
		}
	}
	if len(made) != len(rows) || made[""] {
		t.Errorf("makings told: %v, want the %d agents' alone", made, len(rows))
	}
	if len(ended) != 0 {
		t.Errorf("ends told: %v, want none", ended)
	}
}

// A key a turn made, below a key that was revoked, had ended with it. Its maker
// is an agent's key now, which works, so its own row says it ended.
func TestAKeyThatEndedThroughATurnStaysEnded(t *testing.T) {
	t.Parallel()
	home, fx := folder071(t)
	change(t, home, `UPDATE api_keys SET revoked = created + 1 WHERE name = 'script'`) // Lead's turn was asked with it
	upgraded(t, home)
	q := openQueue(t, home)
	list, err := q.Keys(queue.DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range list {
		if k.Name == "made by Lead" || k.ID == fx.Keys["child"] {
			t.Errorf("%s works after the upgrade, want ended with script", k.Name)
		}
	}
}

// A message 0.7.2 had refused, since a key it came from was revoked, and could
// not withdraw, since a working turn held it, waits still. The upgrade ends it,
// naming the key, and says how many. One that comes from a key that works waits
// on.
func TestAMessageRefusedBeforeStaysRefused(t *testing.T) {
	t.Parallel()
	for _, revoked := range []bool{false, true} {
		home, fx := folder071(t)
		want, state := "Ended 0 waiting", queue.Queued
		if revoked {
			change(t, home, `UPDATE api_keys SET revoked = created + 1 WHERE name = 'script'`)
			want, state = "Ended 1 waiting", queue.Cancelled
		}
		if said := upgraded(t, home); !strings.Contains(said, want) {
			t.Errorf("script revoked %v: the program says\n%s\nwant %q", revoked, said, want)
		}
		j, err := openQueue(t, home).JobByTurn(queue.DefaultTeam, fx.Waiting)
		if err != nil || j.State != state {
			t.Fatalf("script revoked %v: the message is %s (%v), want %s", revoked, j.State, err, state)
		}
		if res, _ := queue.ReadResult(j.Result); revoked && (j.Reason != queue.ReasonRevoked || !strings.Contains(res.Refused, fx.Keys["script"])) {
			t.Errorf("the message ended %q %+v, want revoked, naming script", j.Reason, res)
		}
	}
}

// A settings.db with no agents is from before 0.7.1, and so is a folder with
// none: refused with what to do, before anything is written.
func TestRefusesAFolderWithNoAgentsTable(t *testing.T) {
	t.Parallel()
	for _, missing := range []bool{false, true} {
		home, _ := folder071(t)
		path := filepath.Join(home, "settings.db")
		if missing {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		} else {
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`DROP TABLE agents`); err != nil {
				t.Fatal(err)
			}
			db.Close()
		}
		before := dump(t, filepath.Join(home, "jobs.db"))
		if err := run(home, io.Discard); err == nil || !strings.Contains(err.Error(), "start 0.7.1 or 0.7.2 on it once") {
			t.Errorf("no settings.db %v: %v, want it refused, saying what to do", missing, err)
		}
		if copies, _ := filepath.Glob(filepath.Join(home, "jobs.db.before-*")); len(copies) != 0 || dump(t, filepath.Join(home, "jobs.db")) != before {
			t.Errorf("a refused folder was changed: %v", copies)
		}
	}
}

// An agent removed before the upgrade keeps its home: the upgrade is no word of
// the person's to remove files, so the start after it queues no removal, though
// the agent's turns ran in a home of its own on a machine that is still there.
func TestNoHomeOfARemovedAgentIsRemoved(t *testing.T) {
	t.Parallel()
	home, fx := folder071(t)
	change(t, home, `UPDATE jobs SET spec = json_set(spec, '$.agent_home', 'agent') WHERE json_extract(spec, '$.agent_id') = '`+fx.Agents["Gone"]+`'`)
	upgraded(t, home)
	q := openQueue(t, home)
	st, err := store.Open(filepath.Join(home, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	removals := func() int {
		t.Helper()
		if _, err := jobs.RecordDue(q, st, nil); err != nil {
			t.Fatal(err)
		}
		if err := (&jobs.Lifecycle{Queue: q, Record: st}).CatchUp(); err != nil {
			t.Fatal(err)
		}
		js, err := q.List(queue.DefaultTeam, queue.Filter{Kind: queue.KindRemove}, 10)
		if err != nil {
			t.Fatal(err)
		}
		return len(js)
	}
	if n := removals(); n != 0 {
		t.Errorf("%d removals queued after the upgrade, want none", n)
	}
	// The home is there to be found: the person's own revoke of the root, which
	// ends every agent, does queue it.
	keys, err := q.Keys(queue.DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if k.MadeBy == "" {
			if _, err := q.RevokeKey(queue.DefaultTeam, k.ID, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n := removals(); n != 1 {
		t.Errorf("%d removals queued after the root's revoke, want Gone's home", n)
	}
}

// before072 gives the folder what 0.7.2 added for an on's end: its two columns,
// and the trigger that marks it.
var before072 = []string{`ALTER TABLE ons ADD COLUMN off_why TEXT`, `ALTER TABLE ons ADD COLUMN off_due INTEGER`,
	`CREATE TRIGGER ons_ended AFTER UPDATE OF off ON ons WHEN OLD.off IS NULL AND NEW.off IS NOT NULL
		BEGIN UPDATE ons SET off_due = 1 WHERE id = NEW.id; END`}

// A standing on made by a revoked key, or by a turn that key asked for, fired
// nothing in 0.7.2: its deliveries were refused. The upgrade turns it off, as a
// removed one is, so a turn it watches ends and starts nothing. The same on with
// a live key still fires.
func TestAnOnOfARevokedKeyDoesNotWake(t *testing.T) {
	t.Parallel()
	for _, shape := range []string{"0.7.1", "0.7.2"} {
		for _, maker := range []string{"turn", "key"} {
			for _, revoked := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, made by a %s, revoked %v", shape, maker, revoked), func(t *testing.T) {
					t.Parallel()
					home, fx := folder071(t)
					// Its one turn had ended as the on was made, so it was
					// read then. Let it end anew.
					change(t, home, `DELETE FROM on_fires`)
					if shape == "0.7.2" {
						change(t, home, before072...)
					}
					if maker == "turn" { // Lead's finished turn, which script asked for
						change(t, home, `UPDATE ons SET maker = (SELECT json_object('session', session, 'turn', turn) FROM jobs
							WHERE state = 'finished' AND session = '`+fx.Sessions["Lead"]+`') WHERE id = '`+fx.On+`'`)
					}
					said, want := "Turned off 0 ons", 1
					if revoked {
						change(t, home, `UPDATE api_keys SET revoked = created + 1 WHERE name = 'script'`)
						said, want = "Turned off 1 ons", 0
					}
					if out := upgraded(t, home); !strings.Contains(out, said) {
						t.Errorf("the program says\n%s\nwant %q", out, said)
					}
					var watched string
					db, err := sql.Open("sqlite", filepath.Join(home, "jobs.db"))
					if err != nil {
						t.Fatal(err)
					}
					defer db.Close()
					if err := db.QueryRow(`SELECT turn FROM jobs WHERE kind = 'turn' AND session = ?`, fx.Sessions["Builder"]).Scan(&watched); err != nil {
						t.Fatal(err)
					}
					var keyed bool
					if err := db.QueryRow(`SELECT json_extract(spec, '$.agent_key') IS NOT NULL FROM jobs WHERE state = 'finished' AND session = ?`, fx.Sessions["Lead"]).Scan(&keyed); err != nil {
						t.Fatal(err)
					}
					if keyed != (maker == "turn" && !revoked) {
						t.Errorf("the maker turn has an agent's key: %v", keyed)
					}
					q := openQueue(t, home)
					const seq = 1 << 40 // past where the on began to read
					n, err := q.FireWatchOns(queue.DefaultTeam, func(kind string, after int64, _ int) ([]queue.RecordEvent, error) {
						if after >= seq {
							return nil, nil
						}
						return []queue.RecordEvent{{ID: "evt_ends", Seq: seq, Turn: watched}}, nil
					}, func(string) (queue.DeliverTo, bool, error) { // a copy, which each agent's mode may run in
						return queue.DeliverTo{Workspace: "ws_0123456789abcdef", FolderRef: "fld_0123456789abcdef", Isolate: true}, true, nil
					}, nil, nil)
					if err != nil || n != want {
						var refused string
						_ = db.QueryRow(`SELECT error FROM on_fires`).Scan(&refused)
						t.Errorf("a watched turn's end started %d turns (%v, %q), want %d", n, err, refused, want)
					}
					if !revoked {
						return
					}
					var why []string
					if _, err := q.SettleDue(100, func(d queue.Due) error {
						if d.What == queue.DueOnRemoved && d.On.ID == fx.On {
							why = append(why, d.Why)
						}
						return nil
					}, nil); err != nil {
						t.Fatal(err)
					}
					if !slices.Equal(why, []string{queue.OnWithdrawn}) {
						t.Errorf("the on's end told: %q, want once, withdrawn", why)
					}
				})
			}
		}
	}
}

// What the record was owed before the upgrade is told before what the upgrade
// did, whichever kind it is.
func TestWhatWasDueBeforeComesFirst(t *testing.T) {
	t.Parallel()
	home, _ := folder071(t)
	change(t, home, before072...)
	change(t, home,
		`ALTER TABLE jobs ADD COLUMN asked_due INTEGER`, `ALTER TABLE runners ADD COLUMN gone INTEGER`, `ALTER TABLE runners ADD COLUMN gone_due INTEGER`,
		`UPDATE jobs SET asked_due = 40 WHERE state = 'queued'`, `UPDATE runners SET gone = 1, gone_due = 41`,
		`UPDATE api_keys SET revoked = created + 1 WHERE name = 'script'`) // so an on and a key end too
	upgraded(t, home)
	var told []string
	if _, err := openQueue(t, home).SettleDue(100, func(d queue.Due) error { told = append(told, d.What); return nil }, nil); err != nil {
		t.Fatal(err)
	}
	if len(told) < 5 || !slices.Equal(told[:2], []string{queue.DueTurnAsked, queue.DueRunnerGone}) || slices.Contains(told[2:], queue.DueTurnAsked) ||
		!slices.Contains(told, queue.DueKeyMade) || !slices.Contains(told, queue.DueKeyRevoked) || !slices.Contains(told, queue.DueOnRemoved) {
		t.Errorf("told %v, want what was due before first, then the upgrade's own", told)
	}
}
