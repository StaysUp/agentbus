package main

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// upgrade is one run on the data folder home.
type upgrade struct {
	home string
	// archived: the person said the archived sessions are removed.
	archived bool
	out      io.Writer
	clock    func() time.Time
	now      time.Time
	// stopAt, in tests, fails the run before that write, from 1.
	stopAt, writes int
}

var errStopped = errors.New("stopped by a test")

// step counts one write.
func (u *upgrade) step() error {
	if u.writes++; u.writes == u.stopAt {
		return errStopped
	}
	return nil
}

func (u *upgrade) say(format string, args ...any) { fmt.Fprintf(u.out, format+"\n", args...) }

func (u *upgrade) run() error {
	u.now = u.clock()
	jobs, events := filepath.Join(u.home, "jobs.db"), filepath.Join(u.home, "events.db")
	for _, p := range []string{jobs, events} {
		if _, err := os.Stat(p); err != nil {
			return fmt.Errorf("%s holds no %s: name the data folder of agentbus up or agentbus server", u.home, filepath.Base(p))
		}
	}
	switch err := queue.CheckShape(jobs); {
	case err == nil:
		u.say("This data folder is upgraded already. Nothing was changed.")
		return nil
	case errors.Is(err, queue.ErrTooOld):
		return errors.New("this data folder is from before agentbus 0.7.4: install 0.7.4 and run its upgrade074 on the folder, then run this again. Nothing was changed")
	case errors.Is(err, queue.ErrOtherShape):
		return errors.New("this data folder is of a release this program does not know, such as a later one. Nothing was changed")
	case !errors.Is(err, queue.ErrNotUpgraded):
		return err
	}
	// The store holds the folder's lock, as the service does while it runs, so
	// neither starts beside the other.
	st, err := store.Open(events)
	if errors.Is(err, store.ErrInUse) {
		return errors.New("agentbus is running on this data folder: stop it, then run this again. Nothing was changed")
	}
	if err != nil {
		return err
	}
	defer st.Close()
	db, err := queue.OpenFile(jobs, false)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := noneRuns(db); err != nil {
		return err
	}
	rec, err := readRecord(events)
	if err != nil {
		return fmt.Errorf("the record could not be read, and nothing was changed: %w", err)
	}
	removed := rec.archived(true)
	if len(removed) > 0 && !u.archived {
		u.say("These sessions are archived, and their files were removed then. In 0.7.5 they are removed for good: they leave the list, and take no more turns. What was said, done and spent in them stays.\n")
		u.list(rec, removed)
		return fmt.Errorf("nothing was changed. To keep one of these sessions, start 0.7.4 again, bring it back, and stop agentbus. Then run this again. When the list is right, run: upgrade075 -archived-are-removed %q", u.home)
	}

	saved := jobs + ".before-0.7.5-" + u.now.UTC().Format("20060102T150405.000000000")
	if _, err := db.Exec(`VACUUM INTO ?`, saved); err != nil {
		return fmt.Errorf("jobs.db could not be copied, so nothing was changed: %w", err)
	}
	if err := os.Chmod(saved, 0o600); err != nil {
		return err
	}
	u.say("Copied jobs.db to %s.", saved)
	// The record first: each event is stored once by its id, so a run after a
	// stop adds what is missing. The shape is the last write of all.
	if err := u.record(st, rec, removed); err != nil {
		return fmt.Errorf("the record could not be written whole. Run this again: %w", err)
	}
	if err := u.keys(db); err != nil {
		return fmt.Errorf("the keys were not changed. Run this again: %w", err)
	}
	u.say("\nDone. Start agentbus again.\nTo go back: stop agentbus. Move jobs.db out of the data folder, and jobs.db-wal and jobs.db-shm if they are there. Copy %s to jobs.db, and start 0.7.4.", saved)
	return nil
}

// noneRuns refuses while a turn, or a command a turn handed over, has been
// taken by a runner and has not ended: 0.7.4 started it, and it would end under
// other rules. One no runner has taken yet runs after the upgrade.
func noneRuns(db *sql.DB) error {
	rows, err := db.Query(`SELECT COALESCE(turn, id), COALESCE(session, '') FROM jobs WHERE kind IN (?, ?) AND state IN (?, ?) ORDER BY created, id`,
		queue.KindTurn, queue.KindExec, queue.Taken, queue.Running)
	if err != nil {
		return err
	}
	defer rows.Close()
	var which []string
	for rows.Next() {
		var id, session string
		if err := rows.Scan(&id, &session); err != nil {
			return err
		}
		if session != "" {
			id += " of session " + session
		}
		which = append(which, id)
	}
	if err := rows.Err(); err != nil || len(which) == 0 {
		return err
	}
	return errors.New("work has not ended: " + strings.Join(which, "; ") + ". Start 0.7.4 again, let it end or stop it, stop agentbus, then run this again. Nothing was changed")
}

// record is what the upgrade reads of events.db, as 0.7.4 wrote it.
type record struct {
	workspaces map[string]event.Event // each workspace.created
	sessions   []session              // in the order they were first seen
	archives   map[string]event.Event // each session's latest session.archived
}

type session struct {
	id, workspace, title string
	started              time.Time
}

func readRecord(path string) (*record, error) {
	db, err := queue.OpenFile(path, true)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rec := &record{workspaces: map[string]event.Event{}, archives: map[string]event.Event{}}
	if err := each(db, func(e event.Event) {
		if _, ok := rec.workspaces[e.Workspace]; !ok {
			rec.workspaces[e.Workspace] = e
		}
	}, event.WorkspaceCreated); err != nil {
		return nil, err
	}
	at := map[string]int{}
	if err := each(db, func(e event.Event) {
		if e.Session == "" {
			return
		}
		i, ok := at[e.Session]
		if !ok {
			i = len(rec.sessions)
			at[e.Session] = i
			// One from before workspaces is its own (store.WorkspaceOf).
			rec.sessions = append(rec.sessions, session{id: e.Session, workspace: e.Session, started: e.Time})
		}
		s := &rec.sessions[i]
		switch s.workspace = cmp.Or(e.Workspace, s.workspace); e.Kind {
		case event.SessionRenamed:
			s.title = e.Title
		case event.SessionCreated:
			s.title = e.Title
		default:
			s.title = cmp.Or(s.title, firstLine(e.Text))
		}
	}, event.SessionCreated, event.TurnStarted, event.SessionRenamed); err != nil {
		return nil, err
	}
	return rec, each(db, func(e event.Event) { rec.archives[e.Session] = e }, event.SessionArchived)
}

// each reads every event of kinds, oldest first.
func each(db *sql.DB, f func(event.Event), kinds ...event.Kind) error {
	in, args := "?"+strings.Repeat(", ?", len(kinds)-1), []any{}
	for _, k := range kinds {
		args = append(args, string(k))
	}
	rows, err := db.Query(`SELECT time, data FROM events WHERE kind IN (`+in+`) ORDER BY seq`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var when int64
		var data string
		if err := rows.Scan(&when, &data); err != nil {
			return err
		}
		var e event.Event
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			return err
		}
		e.Time = time.Unix(0, when).UTC()
		f(e)
	}
	return rows.Err()
}

func firstLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 60 {
		s = string(r[:60]) + "..."
	}
	return s
}

// archived are the archived sessions, by when: those whose files the archive
// removed (gone), or the others. An archive that removed files says why it was
// made; one from before 0.7.2 says nothing.
func (r *record) archived(gone bool) []event.Event {
	var out []event.Event
	for _, e := range r.archives {
		if e.Archived && (e.ArchiveWhy != "") == gone {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b event.Event) int {
		return cmp.Or(a.Time.Compare(b.Time), strings.Compare(a.Session, b.Session))
	})
	return out
}

func (u *upgrade) list(rec *record, archives []event.Event) {
	title := map[string]string{}
	for _, s := range rec.sessions {
		title[s.id] = s.title
	}
	for _, e := range archives {
		u.say("  %s  archived %s  %s", e.Session, e.Time.Format("2006-01-02 15:04"), title[e.Session])
	}
}

// batch bounds the events of one write.
const batch = 500

// record writes what the record holds from 0.7.5 on, and says it.
func (u *upgrade) record(st *store.Store, rec *record, removed []event.Event) error {
	var add []event.Event
	several, none, folders := 0, 0, 0
	for _, s := range rec.sessions {
		ws, ok := rec.workspaces[s.workspace]
		if !ok {
			none++
			continue
		}
		f, ok := store.FolderEvent(event.Event{Session: s.id, Time: s.started}, ws)
		switch {
		case ok:
			folders++
			add = append(add, f)
		case len(ws.Folders) > 1:
			several++
		default:
			none++
		}
	}
	for _, e := range removed {
		add = append(add, event.Event{ID: "sr_" + e.Session, Kind: event.SessionRemoved, Time: e.Time, Session: e.Session, By: e.By})
	}
	for part := range slices.Chunk(add, batch) {
		if err := u.step(); err != nil {
			return err
		}
		if _, err := st.AppendOnceAll(part); err != nil {
			return err
		}
	}
	u.say("%d sessions say their working folder and its machine now.", folders)
	if several > 0 {
		u.say("%d sessions work in several folders. They get no working folder, and go on as before.", several)
	}
	if none > 0 {
		u.say("%d sessions have no folder in the record. They were left as they are.", none)
	}
	if len(removed) > 0 {
		u.say("%d archived sessions are removed now. Each machine is asked once more to remove what it holds of them.", len(removed))
		u.list(rec, removed)
	}
	if back := rec.archived(false); len(back) > 0 {
		u.say("%d sessions were archived before 0.7.2, when that only hid them. Their files are there, so they are in the list again:", len(back))
		u.list(rec, back)
	}
	return nil
}

// keys takes removeSession from each agent's key, and marks the folder with the
// new shape, in one transaction.
func (u *upgrade) keys(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	due, err := queue.HighestDue(tx)
	if err != nil {
		return err
	}
	type key struct{ id, agent, by, name, col string }
	var all []key
	rows, err := tx.Query(`SELECT id, COALESCE(agent, ''), COALESCE(made_by, ''), name, policy FROM api_keys WHERE revoked IS NULL ORDER BY created, rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k key
		if err := rows.Scan(&k.id, &k.agent, &k.by, &k.name, &k.col); err != nil {
			return err
		}
		all = append(all, k)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	n, agents, said := 0, map[string]bool{}, ""
	for _, k := range all {
		if k.agent == "" {
			continue
		}
		agents[k.id] = true
		spec, err := queue.ColumnSpec(k.col)
		if err != nil {
			said += fmt.Sprintf("Key %s of agent %s has lines that cannot be read, so it may do nothing. It was left as it is.\n", k.id, k.agent)
			continue
		}
		lines, added := spec.Losing([]policy.Rule{{Action: "removeSession"}})
		if !added {
			continue
		}
		col, err := queue.SpecColumn(lines)
		if err != nil {
			return err
		}
		if err := u.step(); err != nil {
			return err
		}
		due++
		// With the key.updated the record is owed (queue.UpdateKey).
		if _, err := tx.Exec(`INSERT INTO key_changes (id, key, time, version, policy, was, due) SELECT ?, id, ?, version + 1, ?, policy, ? FROM api_keys WHERE id = ?`,
			queue.NewID("evt_"), u.now.UnixNano(), col, due, k.id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE api_keys SET policy = ?, version = version + 1 WHERE id = ?`, col, k.id); err != nil {
			return err
		}
		n++
	}
	// A key an agent's turn made is below that agent's key, so it loses the same.
	by := map[string]string{}
	for _, k := range all {
		by[k.id] = k.by
	}
	for _, k := range all {
		if k.agent != "" {
			continue
		}
		for up, left := k.by, len(all); up != "" && left > 0; up, left = by[up], left-1 {
			if agents[up] {
				said += fmt.Sprintf("Key %s (%s) was made by an agent and is below key %s, so it may not remove a session either. It could archive one before.\n", k.id, k.name, up)
				break
			}
		}
	}
	if err := u.step(); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE meta SET value = ? WHERE key = ?`, queue.Shape, queue.ShapeKey); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	u.say("%d agents' keys now hold forbid removeSession: no agent could archive a session before. To let one remove sessions, take that line off its key: PATCH /api/v0/keys/{id} with its \"version\" and the new \"policy\". An agent you make from now on gets what its maker's key allows.", n)
	fmt.Fprint(u.out, said)
	return nil
}
