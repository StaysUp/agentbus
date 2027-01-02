package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/filestore"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// filesDir is control's file store's folder in the data folder (cmd/agentbus).
const filesDir = "files"

// upgrade is one run on the data folder home.
type upgrade struct {
	home string
	out  io.Writer
	now  func() time.Time
	// at, in tests, is told of each step before it is taken, and fails the run there
	// with the error it answers.
	at func(step string) error
}

// agent is one agent whose row holds texts: its row's fields, the texts by path, and
// the files its row names once they are in the store.
type agent struct {
	id, name string
	row      map[string]json.RawMessage
	texts    map[string]string
	files    map[string]homefiles.File
}

func (u *upgrade) say(format string, args ...any) { fmt.Fprintf(u.out, format+"\n", args...) }

func (u *upgrade) step(name string) error {
	if u.at == nil {
		return nil
	}
	return u.at(name)
}

func (u *upgrade) run() error {
	home, err := filepath.Abs(u.home)
	if err != nil {
		return err
	}
	jobs, record := filepath.Join(home, "jobs.db"), filepath.Join(home, "events.db")
	for _, p := range []string{jobs, record} {
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
			return fmt.Errorf("%s holds no %s: name the data folder of agentbus up or agentbus server. Nothing was changed", home, filepath.Base(p))
		}
	}
	unlock, err := lock(record)
	if err != nil {
		return err
	}
	defer unlock()
	if queue.CheckShape(jobs) != nil || store.CheckShape(record) != nil {
		return errors.New("this data folder is not of agentbus 0.8: start agentbus, which says what to do first. Nothing was changed")
	}
	list, removed, err := read(jobs)
	if err != nil {
		return fmt.Errorf("the agents could not be read, and nothing was changed: %w", err)
	}
	if removed > 0 {
		u.say("%s removed before: left as they are.", count(removed, "agent with texts was", "agents with texts were"))
	}
	if len(list) == 0 {
		u.say("No agent has a text to move. Nothing was changed.")
		return nil
	}
	var bad []string
	for _, a := range list {
		bad = append(bad, a.plan()...)
	}
	if len(bad) > 0 {
		return fmt.Errorf("agentbus 0.8.3 cannot keep these as files:\n  %s\nNothing was changed. Start the release you had, give each another path or take it out of the agent's memory, stop it, then run this again", strings.Join(bad, "\n  "))
	}
	owner, err := ownerOf(record)
	if err != nil {
		return fmt.Errorf("the record's owner could not be read, and nothing was changed: %w", err)
	}
	saved := jobs + ".before-0.8.3-" + u.now().UTC().Format("20060102T150405.000000000")
	if err := u.step("copy"); err != nil {
		return err
	}
	if err := copyDB(jobs, saved); err != nil {
		return fmt.Errorf("jobs.db could not be copied, so nothing was changed: %w", err)
	}
	u.say("Copied jobs.db to %s.", saved)
	if err := u.move(home, jobs, owner, list); err != nil {
		return fmt.Errorf("no agent was changed: %w. Run this again: it starts from the beginning, and makes a copy of its own. The copy this run made stays, and you may remove it", err)
	}
	n := 0
	for _, a := range list {
		n += len(a.texts)
		u.say("%s: %s.", a, count(len(a.texts), "file", "files"))
	}
	u.say("Done: %s of %s. Start agentbus again.", count(n, "file", "files"), count(len(list), "agent", "agents"))
	u.say("To go back: stop agentbus. Move jobs.db out of the data folder, and jobs.db-wal and jobs.db-shm if they are there. Copy %s to jobs.db, and start the release you had.", saved)
	return nil
}

func (a agent) String() string { return strconv.Quote(a.name) + " (" + a.id + ")" }

func count(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + more
}

// lock takes the lock the service holds while it runs, so none starts before this
// is done.
func lock(record string) (func(), error) {
	f, err := os.OpenFile(record+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("the data folder's lock could not be opened: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("agentbus is running on this data folder: stop it, then run this again. Nothing was changed")
	}
	return func() { f.Close() }, nil
}

// read is every agent of the jobs.db at path whose row holds texts, in the order
// they were made, and how many that were removed hold some.
func read(path string) (list []*agent, removed int, err error) {
	db, err := queue.OpenFile(path, true)
	if err != nil {
		return nil, 0, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT id, data, state FROM agents WHERE COALESCE(json_extract(data, '$.memory'), '{}') != '{}' ORDER BY ord, id`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		a := &agent{}
		var data, state string
		if err := rows.Scan(&a.id, &data, &state); err != nil {
			return nil, 0, err
		}
		if state != agentrow.Saved {
			removed++
			continue
		}
		if json.Unmarshal([]byte(data), &a.row) != nil || json.Unmarshal(a.row["memory"], &a.texts) != nil ||
			json.Unmarshal(a.row["name"], &a.name) != nil {
			return nil, 0, fmt.Errorf("the row of agent %s is not one agentbus wrote", a.id)
		}
		list = append(list, a)
	}
	return list, removed, rows.Err()
}

// plan is the files a's texts become, and a line for each that 0.8.3 refuses, with
// the rule that refuses it.
func (a *agent) plan() (bad []string) {
	var tool, login string
	if a.row["files"] != nil {
		return []string{fmt.Sprintf("%s: it has files already", a)}
	}
	if json.Unmarshal(a.row["harness"], &tool) != nil || a.row["login"] == nil || json.Unmarshal(a.row["login"], &login) != nil || login == "" {
		return []string{fmt.Sprintf("%s: an agent of its kind holds no files", a)}
	}
	a.files = map[string]homefiles.File{}
	for _, p := range slices.Sorted(maps.Keys(a.texts)) {
		a.files[p] = homefiles.FileOf([]byte(a.texts[p]))
		if why := agents.FilesWhy(tool, a.files); why != "" {
			delete(a.files, p)
			bad = append(bad, fmt.Sprintf("%s, %s: %s", a, strconv.Quote(p), why))
		}
	}
	return bad
}

// move puts every text of list in the store, then names them all in the rows, in one
// transaction. Until that one ends, every row is as it was: bytes no row names do no
// harm, and the next run puts the same ones.
func (u *upgrade) move(home, jobs string, owner ids.OwnerID, list []*agent) error {
	files, closeFiles, err := openStore(home)
	if err != nil {
		return err
	}
	defer closeFiles()
	now := u.now().UTC()
	var set []queue.AgentData
	for _, a := range list {
		if err := u.step("store"); err != nil {
			return err
		}
		for p, f := range a.files {
			if err := files.Put(context.Background(), f.Hash, strings.NewReader(a.texts[p])); err != nil {
				return fmt.Errorf("a file could not be put in the folder %s: %w", filesDir, err)
			}
		}
		if a.row["files"], err = json.Marshal(a.files); err != nil {
			return err
		}
		if a.row["updated"], err = json.Marshal(now); err != nil {
			return err
		}
		delete(a.row, "memory")
		data, err := json.Marshal(a.row)
		if err != nil {
			return err
		}
		set = append(set, queue.AgentData{ID: a.id, Data: data, Change: agentrow.Change{Keys: []string{a.id + ".files"}}})
	}
	if err := u.step("open"); err != nil {
		return err
	}
	q, err := queue.Open(jobs, u.now, owner)
	if err != nil {
		return err
	}
	defer q.Close()
	if err := u.step("rows"); err != nil {
		return err
	}
	return q.SetAgents(set)
}

// ownerOf is the one owner of the record at path.
func ownerOf(path string) (owner ids.OwnerID, err error) {
	db, err := queue.OpenFile(path, true)
	if err != nil {
		return "", err
	}
	defer db.Close()
	err = db.QueryRow(`SELECT id FROM owner ORDER BY created LIMIT 1`).Scan(&owner)
	return owner, err
}

// copyDB copies the database at path, with what its write-ahead log holds, to to.
func copyDB(path, to string) error {
	db, err := queue.OpenFile(path, false)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(`VACUUM INTO ?`, to); err != nil {
		return err
	}
	return os.Chmod(to, 0o600)
}

// openStore opens control's file store in home, its folder made if it is not there.
func openStore(home string) (filestore.Store, func(), error) {
	data, err := os.OpenRoot(home)
	if err != nil {
		return nil, nil, err
	}
	defer data.Close()
	if err := data.Mkdir(filesDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, nil, err
	}
	root, err := data.OpenRoot(filesDir)
	if err != nil {
		return nil, nil, err
	}
	return filestore.NewDisk(root), func() { root.Close() }, nil
}
