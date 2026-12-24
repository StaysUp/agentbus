package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	_ "modernc.org/sqlite"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/integration"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// upgrade is one run on the data folder home.
type upgrade struct {
	home string
	out  io.Writer
	// stopAt, in tests, fails the run before that write, from 1.
	stopAt, writes int
	clock          func() time.Time

	now  time.Time
	keys []*key // oldest first
	byID map[string]*key
	root string
	// agentKeys are the new keys, by agent id; ended says that agent is
	// removed.
	agentKeys map[string]string
	ended     map[string]bool
	// due is the last mark given to an event the record is owed, from the
	// highest one still due before: the queue writes them, in this order, when
	// it next starts (queue/due.go).
	due int
	// file is the SHA-256 of the integrations.json to bring in, "" for none, and
	// ints what it holds (integrations.go).
	file string
	ints []integration.Row
}

// key is a key as 0.7.2 kept it.
type key struct {
	id, name, hash, policy string
	signIn                 bool
	created                int64
	lastUsed, revoked      sql.NullInt64
	madeBy                 string // a key's id, a turn's, or ""
}

// policyOf is the policy a key other than the root is stored with, as the queue
// reads it (queue.SpecColumn). It changes nothing a key may do (DESIGN_policy.md
// section 10): a key narrows nothing, an agent's own too, whose turns their mode
// narrows as before. was is what 0.7.2 kept on a person's key, direct on every
// one it made; a key that says anything else is not made wider than direct was.
func policyOf(was string) (string, error) {
	if was == policy.Direct {
		return queue.SpecColumn(policy.Spec{})
	}
	return queue.SpecColumn(policy.Spec{Forbid: []policy.Rule{{Action: policy.Permissions.String()}}})
}

var errStopped = errors.New("stopped by a test")

// errOlder: the folder is from before 0.7.1.
var errOlder = errors.New("this data folder is from before agentbus 0.7.1: start 0.7.1 or 0.7.2 on it once, stop it, then run this again. Nothing was changed")

func (u *upgrade) run() error {
	u.now = u.clock()
	jobs := filepath.Join(u.home, "jobs.db")
	if _, err := os.Stat(jobs); err != nil {
		return fmt.Errorf("%s holds no jobs.db: name the data folder of agentbus up or agentbus server", u.home)
	}
	// The service holds this lock while it runs. Held here, none starts
	// before this is done.
	lock, err := os.OpenFile(filepath.Join(u.home, "events.db.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("the data folder's lock could not be opened: %w", err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("agentbus is running on this data folder: stop it, then run this again. Nothing was changed")
	}
	err = queue.CheckShape(jobs)
	done := err == nil
	if err != nil && !errors.Is(err, queue.ErrNotUpgraded) {
		return err
	}
	if err := u.readIntegrations(jobs, done); err != nil {
		return err
	}
	if done && u.file == "" {
		fmt.Fprintln(u.out, "This data folder is upgraded already. Nothing was changed.")
		return nil
	}
	db, err := queue.OpenFile(jobs, false)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var old []agent
	if !done {
		if old, err = u.readBefore(db); err != nil {
			return err
		}
	}
	saved := jobs + ".before-0.7.3-" + u.now.UTC().Format("20060102T150405.000000000")
	if _, err := db.Exec(`VACUUM INTO ?`, saved); err != nil {
		return fmt.Errorf("jobs.db could not be copied, so nothing was changed: %w", err)
	}
	if err := os.Chmod(saved, 0o600); err != nil {
		return err
	}
	fmt.Fprintf(u.out, "Copied jobs.db to %s.\n", saved)

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	said := ""
	if !done {
		if said, err = u.write(tx, old); err != nil {
			return fmt.Errorf("nothing was changed: %w", err)
		}
	}
	if u.file != "" {
		brought, err := u.writeIntegrations(tx)
		if err != nil {
			return fmt.Errorf("nothing was changed: %w", err)
		}
		said += brought
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("nothing was changed: %w", err)
	}
	fmt.Fprintf(u.out, "%sDone. Start agentbus again.\nTo go back: stop agentbus, put %s in the place of jobs.db, and start the older version.\n", said, saved)
	return nil
}

// readBefore are the agents of a folder from before 0.7.3, whose jobs.db is db.
func (u *upgrade) readBefore(db *sql.DB) ([]agent, error) {
	var columns int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('api_keys') WHERE name IN ('policy', 'made_by')`).Scan(&columns); err != nil {
		return nil, err
	}
	if columns != 2 {
		return nil, errOlder
	}
	old, err := u.readAgents()
	if errors.Is(err, errOlder) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("the agents could not be read, so nothing was changed: %w", err)
	}
	return old, nil
}

// exec is one write.
func (u *upgrade) exec(tx *sql.Tx, query string, args ...any) error {
	if u.writes++; u.writes == u.stopAt {
		return errStopped
	}
	_, err := tx.Exec(query, args...)
	return err
}

// owe is the mark of the next event the record is owed.
func (u *upgrade) owe() int {
	u.due++
	return u.due
}

// agent is one agent to store, and its row's state.
type agent struct {
	id, name, mode, state string
	data                  []byte
}

// readAgents are the agents as 0.7.2 read them from settings.db: the defaults,
// each harness on its own subscription, with the rows laid over them, then the
// other rows in their order. A default's row that is removed and says nothing is
// one the folder started without: a turn may still name its harness, so it is
// built in. A folder with no agents there is from before 0.7.1, which made that
// table at its first start (errOlder).
func (u *upgrade) readAgents() ([]agent, error) {
	path := filepath.Join(u.home, "settings.db")
	type row struct {
		data    sql.NullString
		removed bool
	}
	rows, order, created := map[string]row{}, []string{}, ""
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, errOlder
	} else if err != nil {
		return nil, err
	} else {
		db, err := queue.OpenFile(path, true)
		if err != nil {
			return nil, err
		}
		defer db.Close()
		var has int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'agents'`).Scan(&has); err != nil {
			return nil, err
		}
		if has == 0 {
			return nil, errOlder
		}
		if err := db.QueryRow(`SELECT value FROM meta WHERE key = 'created'`).Scan(&created); err != nil {
			return nil, err
		}
		rs, err := db.Query(`SELECT id, data, removed FROM agents ORDER BY ord, id`)
		if err != nil {
			return nil, err
		}
		defer rs.Close()
		for rs.Next() {
			var id string
			var r row
			if err := rs.Scan(&id, &r.data, &r.removed); err != nil {
				return nil, err
			}
			rows[id], order = r, append(order, id)
		}
		if err := rs.Err(); err != nil {
			return nil, err
		}
	}
	owner, err := u.owner()
	if err != nil {
		return nil, err
	}
	// stored is an agent's JSON with what 0.7.2 filled in as it read it: its
	// mode, its home and its owner.
	stored := func(id string, fields map[string]any) (agent, error) {
		if s, _ := fields["mode"].(string); s == "" {
			fields["mode"] = "copy"
		}
		if s, _ := fields["home"].(string); s == "" {
			fields["home"] = "person"
		}
		if o, _ := fields["owner"].(map[string]any); o == nil || o["id"] == nil || o["id"] == "" {
			fields["owner"] = map[string]any{"kind": "person", "id": owner}
		}
		b, err := json.Marshal(fields)
		name, _ := fields["name"].(string)
		mode, _ := fields["mode"].(string)
		return agent{id: id, name: name, mode: mode, data: b}, err
	}
	of := func(id string, r row) (agent, error) {
		if r.removed {
			return agent{id: id, state: agentrow.Removed}, nil
		}
		var fields map[string]any
		if err := json.Unmarshal([]byte(r.data.String), &fields); err != nil || fields["id"] != id {
			return agent{}, fmt.Errorf("the stored agent %q cannot be read", id)
		}
		return stored(id, fields)
	}
	var out []agent
	done := map[string]bool{}
	for _, name := range queue.BuiltIns() {
		h, _ := harness.Get(name)
		r, has := rows[name]
		a, err := agent{id: name, state: agentrow.BuiltIn}, error(nil)
		switch {
		case h.Info().NoModel, has && r.removed && !r.data.Valid:
		case has:
			a, err = of(name, r)
		default:
			a, err = stored(name, map[string]any{"id": name, "name": h.Info().Label, "harness": name, "access": harness.Subscription, "created": created, "updated": created})
		}
		if err != nil {
			return nil, err
		}
		out, done[name] = append(out, a), true
	}
	for _, id := range order {
		if done[id] {
			continue
		}
		a, err := of(id, rows[id])
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// owner is the record's owner, who owns every agent that named none.
func (u *upgrade) owner() (string, error) {
	db, err := queue.OpenFile(filepath.Join(u.home, "events.db"), true)
	if err != nil {
		return "", err
	}
	defer db.Close()
	var id string
	if err := db.QueryRow(`SELECT id FROM owner ORDER BY created LIMIT 1`).Scan(&id); err != nil {
		return "", fmt.Errorf("the record's owner could not be read: %w", err)
	}
	return id, nil
}

// write does the whole upgrade in tx, and answers what it did.
func (u *upgrade) write(tx *sql.Tx, agents []agent) (string, error) {
	// A key may be written before the one that made it: the rows are checked
	// against each other at the commit.
	if err := u.exec(tx, `PRAGMA defer_foreign_keys = 1`); err != nil {
		return "", err
	}
	var err error
	if u.due, err = queue.HighestDue(tx); err != nil {
		return "", err
	}
	if err := u.readKeys(tx); err != nil {
		return "", err
	}
	// Each agent's key is named first, since keys its turns made go below it.
	u.agentKeys, u.ended = map[string]string{}, map[string]bool{}
	for _, a := range agents {
		id, err := queue.NewKeyID()
		if err != nil {
			return "", err
		}
		u.agentKeys[a.id], u.ended[a.id] = id, a.state == agentrow.Removed
	}
	var said strings.Builder
	if err := u.writeKeys(tx, &said); err != nil {
		return "", err
	}
	if err := u.exec(tx, queue.AgentsSchema); err != nil {
		return "", err
	}
	at := u.now.UnixNano()
	n := 0
	for i, a := range agents {
		id := u.agentKeys[a.id]
		made := u.owe()
		var revoked any
		if a.state == agentrow.Removed {
			revoked = at
		}
		lines, err := queue.SpecColumn(policy.Spec{}) // its mode narrows its turns
		if err != nil {
			return "", err
		}
		if err := u.exec(tx, `INSERT INTO api_keys (id, team, name, created, revoked, policy, made_by, agent, made_due) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, queue.DefaultTeam, queue.AgentKeyName(a.id), at, revoked, lines, u.root, a.id, made); err != nil {
			return "", err
		}
		var data any
		if a.data != nil {
			data = string(a.data)
		}
		if err := u.exec(tx, `INSERT INTO agents (id, ord, data, state, key, updated) VALUES (?, ?, ?, ?, ?, ?)`, a.id, i+1, data, a.state, id, at); err != nil {
			return "", err
		}
		if a.state == agentrow.Saved {
			n++
			fmt.Fprintf(&said, "Agent %s (%s, %s) has key %s.\n", a.id, a.name, a.mode, id)
		}
	}
	fmt.Fprintf(&said, "Moved %d agents from settings.db to jobs.db, each with a key of its own.\n", n)
	over, err := u.endRefused(tx)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&said, "Ended %d waiting messages and other jobs that 0.7.2 had refused: a key they came from had ended.\n", over)
	// Before the turns: one whose on goes off here needs no key for it.
	off, err := u.endOns(tx)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&said, "Turned off %d ons that 0.7.2 had refused: the key each came from had ended.\n", off)
	turns, err := u.writeTurns(tx)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&said, "Gave %d turns that wait, run or have a live on their agent's key.\n", turns)
	// The last write: the folder has the new shape.
	return said.String(), u.exec(tx, `INSERT INTO meta (key, value) VALUES (?, ?)`, queue.ShapeKey, queue.Shape)
}

func (u *upgrade) readKeys(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT id, name, key_hash, policy, signin, created, last_used, revoked, COALESCE(made_by, '') FROM api_keys ORDER BY created, rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	u.byID = map[string]*key{}
	for rows.Next() {
		k := &key{}
		if err := rows.Scan(&k.id, &k.name, &k.hash, &k.policy, &k.signIn, &k.created, &k.lastUsed, &k.revoked, &k.madeBy); err != nil {
			return err
		}
		u.keys, u.byID[k.id] = append(u.keys, k), k
	}
	return rows.Err()
}

// writeKeys gives the keys their new table, each below the key that made it; one
// a cockpit sign-in made goes below the key that sign-in holds (maker). All are
// below one root: the oldest key of the person's that works and is no cockpit
// sign-in. A revoked key would end every key below it, and a sign-in is evicted
// by later ones, so neither may be it. With none left, a root is made that has no
// value.
func (u *upgrade) writeKeys(tx *sql.Tx, said *strings.Builder) error {
	endedAt := map[string]int64{}
	for _, k := range u.keys {
		at, over, err := u.endedAt(tx, k.id)
		if err != nil {
			return err
		}
		if over != nil {
			endedAt[k.id] = at
		} else if u.root == "" && !k.signIn && k.madeBy == "" {
			u.root = k.id
		}
	}
	for _, s := range []string{`DROP INDEX IF EXISTS api_keys_made_by`, `ALTER TABLE api_keys RENAME TO api_keys_before`, queue.KeysSchema} {
		if err := u.exec(tx, s); err != nil {
			return err
		}
	}
	root, err := queue.SpecColumn(policy.Root())
	if err != nil {
		return err
	}
	if k := u.byID[u.root]; k != nil {
		fmt.Fprintf(said, "Key %s (%s) is the root key.\n", k.id, k.name)
	} else {
		id, err := queue.NewKeyID()
		if err != nil {
			return err
		}
		u.root = id
		if err := u.exec(tx, `INSERT INTO api_keys (id, team, name, created, policy, made_due) VALUES (?, ?, 'root key', ?, ?, ?)`, id, queue.DefaultTeam, u.now.UnixNano(), root, u.owe()); err != nil {
			return err
		}
		fmt.Fprintf(said, "No key of yours could be the root, so key %s was made. It has no value.\n", id)
	}
	byAgents, orphans := 0, []*key(nil)
	for _, k := range u.keys {
		var byTurn, revoked, used, over any
		madeBy := ""
		if k.revoked.Valid {
			revoked = k.revoked.Int64
		}
		if k.id != u.root {
			made := u.maker(k.madeBy)
			if madeBy, err = u.keyNow(tx, made); err != nil {
				return err
			}
			// When the keys above it are others now, one that worked no more,
			// since a key above it was revoked, says so itself from now on.
			_, stays := endedAt[made]
			if at, ended := endedAt[k.id]; ended && !stays && !k.revoked.Valid {
				revoked, over = at, u.owe()
			}
			if made != "" && u.byID[made] == nil { // a turn
				if made == k.madeBy {
					byTurn = made
				}
				if madeBy != u.root {
					byAgents++
				} else if revoked == nil {
					orphans = append(orphans, k)
				}
			}
		}
		if k.lastUsed.Valid {
			used = k.lastUsed.Int64
		}
		lines := root
		if k.id != u.root {
			if lines, err = policyOf(k.policy); err != nil {
				return err
			}
		}
		if err := u.exec(tx, `INSERT INTO api_keys (id, team, name, signin, key_hash, created, last_used, revoked, policy, made_by, by_turn, revoked_due) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			k.id, queue.DefaultTeam, k.name, k.signIn, k.hash, k.created, used, revoked, lines, sql.NullString{String: madeBy, Valid: madeBy != ""}, byTurn, over); err != nil {
			return err
		}
	}
	fmt.Fprintf(said, "Kept %d keys, each below the key that made it. %d that agents made are below their agent's key.\n", len(u.keys), byAgents)
	for _, k := range orphans {
		fmt.Fprintf(said, "Key %s (%s) was made by an agent that is no longer here. It goes on working, below the root key. Revoke it if you do not need it: DELETE /api/v0/keys/%s.\n", k.id, k.name, k.id)
	}
	for _, s := range []string{`DROP TABLE api_keys_before`,
		// They served the walk down a revoked key's turns, which is gone.
		`DROP INDEX IF EXISTS jobs_maker_made_by`, `DROP INDEX IF EXISTS jobs_maker_chain`,
		`DROP INDEX IF EXISTS jobs_maker_result`, `DROP INDEX IF EXISTS jobs_maker_retry`} {
		if err := u.exec(tx, s); err != nil {
			return err
		}
	}
	return nil
}

// maker is who made what ref made: ref itself, a key's or a turn's id, or, for a
// cockpit sign-in's key, whoever made that sign-in, up to the first that is no
// sign-in. A sign-in only holds its maker's key in a browser, so its end ends
// nothing it made (queue.actingKey).
func (u *upgrade) maker(ref string) string {
	for k := u.byID[ref]; k != nil && k.signIn; k = u.byID[ref] {
		ref = k.madeBy
	}
	return ref
}

// keyNow is the key of made, a maker: the key itself, a turn's agent's, or the
// root for none.
func (u *upgrade) keyNow(tx *sql.Tx, made string) (string, error) {
	switch {
	case made == "":
		return u.root, nil
	case u.byID[made] != nil:
		return made, nil
	}
	return u.keyOfTurn(tx, made)
}

// endedAt says which key ended what traces back to refs, keys and turns, and
// when, as 0.7.2 told it: the first revoked key above them; nil for none. The way
// up from a key was the key or the turn that made it, and from a turn or another
// job its key, the turn that asked for it, the one whose result it delivered, the
// one it went on with, the on's maker, and who asked for the folder job.
func (u *upgrade) endedAt(tx *sql.Tx, refs ...string) (at int64, over *key, err error) {
	seen := map[string]bool{"": true}
	for todo := refs; len(todo) > 0; {
		ref := todo[0]
		todo = todo[1:]
		if seen[ref] {
			continue
		}
		seen[ref] = true
		if strings.HasPrefix(ref, "key_") {
			k := u.byID[ref]
			switch {
			case k == nil:
				return u.now.UnixNano(), &key{id: ref}, nil
			case k.revoked.Valid:
				return k.revoked.Int64, k, nil
			}
			todo = append(todo, k.madeBy)
			continue
		}
		up, err := above(tx.QueryRow(`SELECT `+aboveCols+` FROM jobs WHERE turn = ?`, ref))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, nil, err
		}
		todo = append(todo, up...)
	}
	return 0, nil, nil
}

// aboveCols are what a job traces back to, which above reads.
const aboveCols = `COALESCE(json_extract(links, '$.key_id'), ''), COALESCE(json_extract(links, '$.made_by'), ''), COALESCE(json_extract(links, '$.chain.by'), ''),
	COALESCE(json_extract(links, '$.result_of.turn'), ''), COALESCE(json_extract(links, '$.retry.of'), ''),
	COALESCE(json_extract(links, '$.apply_by.key_id'), ''), COALESCE(json_extract(links, '$.apply_by.turn'), '')`

func above(row interface{ Scan(...any) error }, first ...any) ([]string, error) {
	up := make([]string, 7)
	for i := range up {
		first = append(first, &up[i])
	}
	return up, row.Scan(first...)
}

// endRefused ends the jobs that wait though a key above them had ended. 0.7.2
// refused each when a runner would take it: a message a revoke could not
// withdraw, since a working turn held it, above all. A turn is held to its
// agent's key alone now, which has not ended, so it would run.
func (u *upgrade) endRefused(tx *sql.Tx) (int, error) {
	rows, err := tx.Query(`SELECT id, `+aboveCols+` FROM jobs WHERE state = ? AND ended IS NULL ORDER BY created, id`, queue.Queued)
	if err != nil {
		return 0, err
	}
	type job struct {
		id string
		up []string
	}
	var jobs []job
	for rows.Next() {
		var j job
		if j.up, err = above(rows, &j.id); err != nil {
			rows.Close()
			return 0, err
		}
		jobs = append(jobs, j)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	n := 0
	for _, j := range jobs {
		_, over, err := u.endedAt(tx, j.up...)
		if err != nil {
			return 0, err
		}
		if over == nil {
			continue
		}
		if u.writes++; u.writes == u.stopAt {
			return 0, errStopped
		}
		if err := queue.EndRefused(tx, j.id, &queue.KeyEnded{ID: over.id, Name: over.name}, u.now); err != nil {
			return 0, err
		}
		n++
	}
	return n, nil
}

// endOns turns off each live on whose maker, a key or a turn, had ended. 0.7.2
// refused what it delivered. A delivery is held to its maker's own key now, which
// for a turn is its agent's and has not ended, so the on would fire. It is kept as
// one that was removed is, and its on.removed is due. One that goes on and that a
// cockpit sign-in made is from now on the key's that sign-in holds, so it does not
// end with the browser's.
func (u *upgrade) endOns(tx *sql.Tx) (int, error) {
	rows, err := tx.Query(`SELECT id, event, COALESCE(json_extract(maker, '$.key'), ''), COALESCE(json_extract(maker, '$.turn'), '') FROM ons WHERE off IS NULL ORDER BY created, id`)
	if err != nil {
		return 0, err
	}
	type on struct{ id, event, key, turn string }
	var ons []on
	for rows.Next() {
		var o on
		if err := rows.Scan(&o.id, &o.event, &o.key, &o.turn); err != nil {
			rows.Close()
			return 0, err
		}
		ons = append(ons, o)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	// 0.7.1 did not say why an on ended.
	for _, column := range []string{"off_why", "off_due"} {
		var has bool
		if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM pragma_table_info('ons') WHERE name = ?)`, column).Scan(&has); err != nil {
			return 0, err
		}
		if !has {
			if err := u.exec(tx, `ALTER TABLE ons ADD COLUMN `+column+map[string]string{"off_why": " TEXT", "off_due": " INTEGER"}[column]); err != nil {
				return 0, err
			}
		}
	}
	n := 0
	for _, o := range ons {
		_, over, err := u.endedAt(tx, o.key, o.turn)
		if err != nil {
			return 0, err
		}
		if over == nil {
			// One a sign-in made is the key's that sign-in holds.
			if made := u.maker(o.key); o.turn == "" && made != o.key {
				id, err := u.keyNow(tx, made)
				if err != nil {
					return 0, err
				}
				if err := u.exec(tx, `UPDATE ons SET maker = json_set(maker, '$.key', ?) WHERE id = ?`, id, o.id); err != nil {
					return 0, err
				}
			}
			continue
		}
		if err := u.exec(tx, `UPDATE ons SET off = ?, off_why = ? WHERE id = ?`, u.now.UnixNano(), queue.OnWithdrawn, o.id); err != nil {
			return 0, err
		}
		// A write of its own: 0.7.2's trigger has marked it on the one above,
		// with a number that knows nothing of this run's marks.
		if queue.Delivers(o.event) {
			if err := u.exec(tx, `UPDATE ons SET off_due = ? WHERE id = ?`, u.owe(), o.id); err != nil {
				return 0, err
			}
		}
		n++
	}
	return n, nil
}

// keyOfTurn is the key turn acts with now: its agent's, or the root when the
// agent is gone or was never saved here.
func (u *upgrade) keyOfTurn(tx *sql.Tx, turn string) (string, error) {
	var id, h string
	err := tx.QueryRow(`SELECT COALESCE(json_extract(spec, '$.agent_id'), ''), COALESCE(json_extract(spec, '$.agent'), '') FROM jobs WHERE turn = ?`, turn).Scan(&id, &h)
	if errors.Is(err, sql.ErrNoRows) {
		return u.root, nil
	}
	if err != nil {
		return "", err
	}
	if id == "" {
		id = h
	}
	if k := u.agentKeys[id]; k != "" && !u.ended[id] {
		return k, nil
	}
	return u.root, nil
}

// writeTurns gives each turn that is not over its second key: the turns and
// commands that wait or run, and the turns whose on is still live, since what it
// delivers is asked with that turn's key.
func (u *upgrade) writeTurns(tx *sql.Tx) (int, error) {
	rows, err := tx.Query(`SELECT id, kind, turn, COALESCE(json_extract(links, '$.chain.by'), '') FROM jobs
		WHERE turn IS NOT NULL AND kind IN ('turn', 'exec') AND (ended IS NULL OR turn IN (SELECT json_extract(maker, '$.turn') FROM ons WHERE off IS NULL))`)
	if err != nil {
		return 0, err
	}
	type job struct{ id, acts string }
	var jobs []job
	for rows.Next() {
		var id, kind, turn, asker string
		if err := rows.Scan(&id, &kind, &turn, &asker); err != nil {
			rows.Close()
			return 0, err
		}
		if kind == queue.KindExec {
			turn = asker // a command acts with the key of the turn that handed it over
		}
		jobs = append(jobs, job{id, turn})
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	for _, j := range jobs {
		k, err := u.keyOfTurn(tx, j.acts)
		if err != nil {
			return 0, err
		}
		if err := u.exec(tx, `UPDATE jobs SET spec = json_set(spec, '$.agent_key', ?) WHERE id = ?`, k, j.id); err != nil {
			return 0, err
		}
	}
	return len(jobs), nil
}
