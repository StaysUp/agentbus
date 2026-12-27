package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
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

	now    time.Time
	agents []*agent // in their order
	keys   []*key   // oldest first
	byID   map[string]*key
	// due is the last mark given to an event the record is owed, from the
	// highest one still due before (queue/due.go).
	due int
}

// agent is one agent's row.
type agent struct {
	id, state, key string
	name, mode     string // of a saved one
	data           map[string]json.RawMessage
}

var errStopped = errors.New("stopped by a test")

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
	switch err := queue.CheckShape(jobs); {
	case err == nil:
		fmt.Fprintln(u.out, "This data folder is upgraded already. Nothing was changed.")
		return nil
	case errors.Is(err, queue.ErrTooOld):
		return errors.New("this data folder is from before agentbus 0.7.3: install 0.7.3 and run its upgrade073 on the folder, then run this again. Nothing was changed")
	case errors.Is(err, queue.ErrOtherShape):
		return errors.New("this data folder is of a release this program does not know, such as a later one. Nothing was changed")
	case !errors.Is(err, queue.ErrNotUpgraded):
		return err
	}
	db, err := queue.OpenFile(jobs, false)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := u.integrationsRead(db); err != nil {
		return err
	}
	if err := noneRuns(db); err != nil {
		return err
	}
	set, err := readSettings(filepath.Join(u.home, "settings.db"))
	if err != nil {
		return fmt.Errorf("the settings could not be read, so this could not say what stops applying, and nothing was changed: %w", err)
	}
	saved := jobs + ".before-0.7.4-" + u.now.UTC().Format("20060102T150405.000000000")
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
	said, err := u.write(tx)
	if err != nil {
		return fmt.Errorf("nothing was changed: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("nothing was changed: %w", err)
	}
	fmt.Fprintf(u.out, "%s%s%s\nDone. Start agentbus again.\nTo go back: stop agentbus. Move jobs.db out of the data folder, and jobs.db-wal and jobs.db-shm if they are there. Copy %s to jobs.db, and start 0.7.3.\n",
		said, u.sayMore(set), set.say(), saved)
	return nil
}

// integrationsRead refuses a folder with an integrations.json that 0.7.3 has
// not brought into jobs.db: 0.7.3 does not start beside one, and this program
// does not know it. jobs.db names the one it read by its SHA-256.
func (u *upgrade) integrationsRead(db *sql.DB) error {
	path := filepath.Join(u.home, "integrations", "integrations.json")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%s could not be read, and it may hold integrations. Nothing was changed: %w", path, err)
	}
	var read string
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = 'integrations.json'`).Scan(&read); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if sum := sha256.Sum256(b); read != hex.EncodeToString(sum[:]) {
		return fmt.Errorf("%s holds integrations of a test build, which jobs.db does not have: run the upgrade073 of 0.7.3 on the folder first, then run this again. Nothing was changed", path)
	}
	return nil
}

// noneRuns refuses while a turn, or a command a turn handed over, has been
// taken by a runner and has not ended: 0.7.3 started it, and it would end under
// other rules. One no runner has taken yet runs after the upgrade.
func noneRuns(db *sql.DB) error {
	rows, err := db.Query(`SELECT COALESCE(turn, id), kind, state, COALESCE(session, '') FROM jobs WHERE kind IN (?, ?) AND state IN (?, ?) ORDER BY created, id`,
		queue.KindTurn, queue.KindExec, queue.Taken, queue.Running)
	if err != nil {
		return err
	}
	defer rows.Close()
	var which []string
	for rows.Next() {
		var id, kind, state, session string
		if err := rows.Scan(&id, &kind, &state, &session); err != nil {
			return err
		}
		what, does := "turn ", " runs"
		if kind == queue.KindExec {
			what = "command "
		}
		if state == queue.Taken {
			does = " is being set up"
		}
		if session != "" {
			does = " of session " + session + does
		}
		which = append(which, what+id+does)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(which) == 0 {
		return nil
	}
	return errors.New("work has not ended: " + strings.Join(which, "; ") + ". Start 0.7.3 again, let it end or stop it, stop agentbus, then run this again. Nothing was changed")
}

// exec is one write.
func (u *upgrade) exec(tx *sql.Tx, query string, args ...any) (int64, error) {
	if u.writes++; u.writes == u.stopAt {
		return 0, errStopped
	}
	res, err := tx.Exec(query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// owe is the mark of the next event the record is owed.
func (u *upgrade) owe() int {
	u.due++
	return u.due
}

// write does the whole upgrade in tx, and answers what it did.
func (u *upgrade) write(tx *sql.Tx) (string, error) {
	var err error
	if u.due, err = queue.HighestDue(tx); err != nil {
		return "", err
	}
	if err := u.readAgents(tx); err != nil {
		return "", err
	}
	if err := u.readKeys(tx); err != nil {
		return "", err
	}
	var said strings.Builder
	if err := u.writeAgents(tx, &said); err != nil {
		return "", err
	}
	u.copyAgents(&said)
	u.noBox(&said)
	if err := u.writeKeys(tx); err != nil {
		return "", err
	}
	if err := u.writeTurns(tx, &said); err != nil {
		return "", err
	}
	// The last write: the folder has the new shape.
	_, err = u.exec(tx, `UPDATE meta SET value = ? WHERE key = ?`, queue.Shape, queue.ShapeKey)
	return said.String(), err
}

func (u *upgrade) readAgents(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT id, data, state, key FROM agents ORDER BY ord, id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		a := &agent{}
		var data sql.NullString
		if err := rows.Scan(&a.id, &data, &a.state, &a.key); err != nil {
			return err
		}
		if a.state == agentrow.Saved {
			var f struct{ ID, Name, Mode string }
			if json.Unmarshal([]byte(data.String), &a.data) != nil || json.Unmarshal([]byte(data.String), &f) != nil || f.ID != a.id {
				return fmt.Errorf("the stored agent %q cannot be read", a.id)
			}
			a.name, a.mode = f.Name, f.Mode
		}
		u.agents = append(u.agents, a)
	}
	return rows.Err()
}

// writeAgents makes each Direct agent ask for no box, and each Sandbox agent a
// Copy one. The record is owed a settings.changed of each, as of any edit.
func (u *upgrade) writeAgents(tx *sql.Tx, said *strings.Builder) error {
	now := u.now.UTC()
	for _, a := range u.agents {
		field, value := "", ""
		switch {
		case a.state != agentrow.Saved:
		case a.mode == policy.Direct:
			field, value = "box", policy.BoxNone
		case a.mode == "sandbox":
			field, value = "mode", policy.Copy
			fmt.Fprintf(said, "Agent %s (%s) was a Sandbox agent and is a Copy agent now. It works in the same box. Its tool's own permission checks are off there.\n", a.id, a.name)
		}
		if field == "" {
			continue
		}
		v, _ := json.Marshal(value)
		at, _ := json.Marshal(now)
		a.data[field], a.data["updated"] = v, at
		data, err := json.Marshal(a.data)
		if err != nil {
			return err
		}
		if _, err := u.exec(tx, `UPDATE agents SET data = ?, updated = ? WHERE id = ?`, string(data), now.UnixNano(), a.id); err != nil {
			return err
		}
		keys, _ := json.Marshal([]string{a.id + "." + field})
		if _, err := u.exec(tx, `INSERT INTO agent_changes (id, time, keys, due) VALUES (?, ?, ?, ?)`, queue.NewID("evt_"), now.UnixNano(), string(keys), u.owe()); err != nil {
			return err
		}
	}
	return nil
}

// writeTurns gives the ask for no box to each turn that 0.7.3 ran, or would
// have run, with none, and that something still reads it from: one that waits,
// and one whose on still delivers, since a result runs as the turn that made
// the on does (queue.builtInBox). In 0.7.3 a turn in the folder as it is, not
// in a copy, was one.
func (u *upgrade) writeTurns(tx *sql.Tx, said *strings.Builder) error {
	n, err := u.exec(tx, `UPDATE jobs SET spec = json_set(spec, '$.agent_box', ?)
		WHERE kind = ? AND COALESCE(json_extract(spec, '$.isolate'), 0) = 0
		AND COALESCE(json_extract(spec, '$.repo'), '') = '' AND COALESCE(json_extract(spec, '$.repo_ref'), '') = ''
		AND (ended IS NULL OR turn IN (SELECT json_extract(maker, '$.turn') FROM ons WHERE off IS NULL))`, policy.BoxNone, queue.KindTurn)
	if err == nil && n > 0 {
		fmt.Fprintf(said, "%d turns that wait, or have a live on, go on with no box, as before.\n", n)
	}
	return err
}
