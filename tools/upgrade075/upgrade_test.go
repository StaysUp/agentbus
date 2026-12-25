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
	"testing"

	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// fixture names what the 0.7.4 folder holds (testdata/makefixture.go.txt).
type fixture struct {
	FolderRef              string `json:"folder_ref"`
	Machine, Waits         string
	Agents, Keys, Sessions map[string]string
}

// folder074 is a data folder 0.7.4 wrote: sessions with one folder and with
// several, two archived ones (one with a turn that waits), one archived and
// brought back, one archived as before 0.7.2; and agents, one removed, one that
// may delete nothing, and one that made a key.
func folder074(t *testing.T) (string, fixture) {
	t.Helper()
	home := t.TempDir()
	f, err := os.Open("testdata/v074.tar.gz")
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

// rows are the rows of query on file in home, one line each.
func rows(t *testing.T, home, file, query string, args ...any) string {
	t.Helper()
	db, err := queue.OpenFile(filepath.Join(home, file), true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r, err := db.Query(query, args...)
	if err != nil {
		t.Fatal(query, err)
	}
	defer r.Close()
	cols, _ := r.Columns()
	var b strings.Builder
	for r.Next() {
		vals := make([]any, len(cols))
		for i := range vals {
			vals[i] = new(sql.NullString)
		}
		if err := r.Scan(vals...); err != nil {
			t.Fatal(err)
		}
		for _, v := range vals {
			fmt.Fprintf(&b, "%s|", v.(*sql.NullString).String)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// held is all the upgrade may change: the record, the keys, their changes and
// the shape.
func held(t *testing.T, home string) string {
	t.Helper()
	return rows(t, home, "events.db", `SELECT seq, data FROM events ORDER BY seq`) +
		rows(t, home, "jobs.db", `SELECT id, policy, version FROM api_keys ORDER BY id`) +
		rows(t, home, "jobs.db", `SELECT key, policy FROM key_changes ORDER BY key`) +
		rows(t, home, "jobs.db", `SELECT value FROM meta WHERE key = ?`, queue.ShapeKey)
}

func upgraded(t *testing.T, home string) string {
	t.Helper()
	var out bytes.Buffer
	if err := run(home, true, &out); err != nil {
		t.Fatal(err, out.String())
	}
	return out.String()
}

// refused runs the program, which must refuse with want and change nothing.
func refused(t *testing.T, home string, archived bool, want string) string {
	t.Helper()
	before := held(t, home)
	var out bytes.Buffer
	err := run(home, archived, &out)
	if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(strings.ToLower(err.Error()), "nothing was changed") {
		t.Fatalf("it says %v, want %q and that nothing was changed", err, want)
	}
	if copies, _ := filepath.Glob(filepath.Join(home, "*.before-*")); held(t, home) != before || len(copies) != 0 {
		t.Errorf("the folder changed (copies %v)", copies)
	}
	return out.String()
}

func openStore(t *testing.T, home string) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(home, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// Archived sessions are told first, and nothing is changed until the person
// says so. One brought back, and one that archive only hid, are not among them.
func TestArchivedSessionsAreToldFirst(t *testing.T) {
	t.Parallel()
	home, fx := folder074(t)
	said := refused(t, home, false, "-archived-are-removed")
	for name, want := range map[string]bool{"archived": true, "waiting": true, "back": false, "viewed": false, "plain": false} {
		if strings.Contains(said, fx.Sessions[name]) != want {
			t.Errorf("session %s listed: %v, want %v\n%s", name, !want, want, said)
		}
	}
}

// Each session with one folder says where it works, as a new one does. One in
// several says none. An archive that removed files is a removal, at its time,
// and any other session is an ordinary one.
func TestSessionsReadAsNewOnes(t *testing.T) {
	t.Parallel()
	home, fx := folder074(t)
	archivedAt := rows(t, home, "events.db", `SELECT time FROM events WHERE kind = 'session.archived' AND session = ? ORDER BY seq DESC LIMIT 1`, fx.Sessions["archived"])
	was := rows(t, home, "events.db", `SELECT seq, data FROM events ORDER BY seq`)
	said := upgraded(t, home)
	if now := rows(t, home, "events.db", `SELECT seq, data FROM events ORDER BY seq`); !strings.HasPrefix(now, was) {
		t.Error("an event the record held before was changed")
	}
	if got := rows(t, home, "events.db", `SELECT time FROM events WHERE kind = 'session.removed' AND session = ?`, fx.Sessions["archived"]); got != archivedAt {
		t.Errorf("removed at %q, want the archive's time %q", got, archivedAt)
	}
	st := openStore(t, home)
	snap, err := st.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, x := range snap.Sessions {
		name := ""
		for n, id := range fx.Sessions {
			if id == x.ID {
				name = n
			}
		}
		if name == "" {
			t.Errorf("a session the fixture does not name: %+v", x)
			continue
		}
		seen++
		want := store.SessionPlace{FolderRef: fx.FolderRef, Runner: fx.Machine}
		if name == "several" {
			want = store.SessionPlace{}
		}
		if got, err := st.PlaceOf(ids.SessionID(x.ID)); err != nil || got != want {
			t.Errorf("session %s works in %+v (%v), want %+v", name, got, err, want)
		}
		if gone := name == "archived" || name == "waiting"; (x.Removed != nil) != gone {
			t.Errorf("session %s removed: %v, want %v", name, x.Removed, gone)
		}
	}
	if seen != len(fx.Sessions) {
		t.Errorf("%d sessions, want %d", seen, len(fx.Sessions))
	}
	for _, want := range []string{"1 sessions work in several folders", "2 archived sessions are removed now", "1 sessions were archived before 0.7.2"} {
		if !strings.Contains(said, want) {
			t.Errorf("it does not say %q:\n%s", want, said)
		}
	}
}

// No agent gains a removal, and nobody loses or gains anything else, but the
// key an agent's turn made, which is told.
func TestNoAgentGainsARemoval(t *testing.T) {
	t.Parallel()
	home, fx := folder074(t)
	before := chains(t, home)
	said := upgraded(t, home)
	after := chains(t, home)
	agents := map[string]bool{}
	for _, l := range strings.Fields(rows(t, home, "jobs.db", `SELECT id FROM api_keys WHERE COALESCE(agent, '') <> '' AND revoked IS NULL`)) {
		agents[strings.Trim(l, "|")] = true
	}
	agents[fx.Keys["by Maker"]] = true
	if len(before) != len(after) || len(agents) < 5 {
		t.Fatalf("%d keys, %d before, %d of agents", len(after), len(before), len(agents))
	}
	for id := range before {
		for action, level := range policy.Actions() {
			if action == policy.Use {
				continue
			}
			ask := policy.Ask{Action: action, Level: level}
			had, has := policy.Decide(before[id], ask).Allow, policy.Decide(after[id], ask).Allow
			if action == "removeSession" && agents[id] {
				had = false
			}
			if had != has {
				t.Errorf("key %s may %s: %v, want %v", id, action, has, had)
			}
		}
	}
	if !strings.Contains(said, "Key "+fx.Keys["by Maker"]+" (by Maker) was made by an agent") {
		t.Errorf("the key an agent made is not told:\n%s", said)
	}
	// A key that forbids every delete already is left as it is.
	if v := rows(t, home, "jobs.db", `SELECT version FROM api_keys WHERE id = ?`, fx.Keys["No delete"]); v != "1|\n" {
		t.Errorf("the key that may delete nothing is at version %s, want it left", v)
	}
	q, err := queue.Open(filepath.Join(home, "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatalf("this release's queue on the upgraded folder: %v", err)
	}
	q.Close()
}

// chains are the keys that work, each with its chain, the root first.
func chains(t *testing.T, home string) map[string][]policy.Link {
	t.Helper()
	type row struct {
		by   string
		spec *policy.Spec
	}
	all := map[string]row{}
	for _, l := range strings.Split(strings.TrimSpace(rows(t, home, "jobs.db", `SELECT id, COALESCE(made_by, ''), policy FROM api_keys WHERE revoked IS NULL`)), "\n") {
		f := strings.SplitN(l, "|", 3)
		spec, err := queue.ColumnSpec(strings.TrimSuffix(f[2], "|"))
		if err != nil {
			t.Fatal(l, err)
		}
		all[f[0]] = row{f[1], &spec}
	}
	out := map[string][]policy.Link{}
	for id := range all {
		var up []policy.Link
		for at := id; at != ""; at = all[at].by {
			up = append(up, policy.Link{Key: at, Spec: all[at].spec})
		}
		slices.Reverse(up)
		out[id] = up
	}
	return out
}

// A stop before any write is finished by the next run, which leaves the same as
// one that never stopped. A run after that changes nothing.
func TestAStopIsFinishedByTheNextRun(t *testing.T) {
	t.Parallel()
	whole, _ := folder074(t)
	full := &upgrade{home: whole, archived: true, out: io.Discard, clock: clock.Now}
	if err := full.run(); err != nil {
		t.Fatal(err)
	}
	shape := func(home string) string {
		return rows(t, home, "events.db", `SELECT kind, session, time, json_extract(data, '$.id'), json_extract(data, '$.folder_ref'), json_extract(data, '$.runner') FROM events ORDER BY seq`) +
			rows(t, home, "jobs.db", `SELECT id, policy, version FROM api_keys ORDER BY id`) + rows(t, home, "jobs.db", `SELECT COUNT(*), COUNT(DISTINCT due) FROM key_changes`)
	}
	want := shape(whole)
	if full.writes < 4 {
		t.Fatalf("%d writes, want the record, the keys and the shape", full.writes)
	}
	for at := 1; at <= full.writes; at++ {
		home, _ := folder074(t)
		if err := (&upgrade{home: home, archived: true, out: io.Discard, clock: clock.Now, stopAt: at}).run(); !errors.Is(err, errStopped) {
			t.Fatalf("stopped at write %d: %v", at, err)
		}
		if err := queue.CheckShape(filepath.Join(home, "jobs.db")); !errors.Is(err, queue.ErrNotUpgraded) {
			t.Errorf("after a stop at write %d the folder is %v, want it not upgraded", at, err)
		}
		upgraded(t, home)
		if got := shape(home); got != want {
			t.Errorf("after a stop at write %d and another run:\n%s\nwant\n%s", at, got, want)
		}
	}
	before := held(t, whole)
	if said := upgraded(t, whole); !strings.Contains(said, "upgraded already") || held(t, whole) != before {
		t.Errorf("a run on an upgraded folder: %s", said)
	}
}

// The copy it makes is jobs.db as it was: the way back.
func TestTheCopyIsTheWayBack(t *testing.T) {
	t.Parallel()
	home, _ := folder074(t)
	keys := `SELECT id, policy, version FROM api_keys ORDER BY id`
	before := rows(t, home, "jobs.db", keys)
	upgraded(t, home)
	copies, _ := filepath.Glob(filepath.Join(home, "jobs.db.before-0.7.5-*"))
	if len(copies) != 1 {
		t.Fatalf("copies: %v", copies)
	}
	if rows(t, home, filepath.Base(copies[0]), keys) != before || !errors.Is(queue.CheckShape(copies[0]), queue.ErrNotUpgraded) {
		t.Error("the copy is not jobs.db as it was")
	}
	if fi, err := os.Stat(copies[0]); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the copy's mode: %v %v", fi.Mode(), err)
	}
}

func TestItRefuses(t *testing.T) {
	t.Parallel()
	exec := func(home, stmt string, args ...any) {
		t.Helper()
		db, err := queue.OpenFile(filepath.Join(home, "jobs.db"), false)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if res, err := db.Exec(stmt, args...); err != nil {
			t.Fatal(err)
		} else if n, _ := res.RowsAffected(); n == 0 {
			t.Fatal("no row: " + stmt)
		}
	}
	t.Run("while agentbus runs", func(t *testing.T) {
		home, _ := folder074(t)
		openStore(t, home)
		refused(t, home, true, "agentbus is running")
	})
	t.Run("while a turn runs", func(t *testing.T) {
		home, fx := folder074(t)
		exec(home, `UPDATE jobs SET state = 'running' WHERE turn = ?`, fx.Waits)
		refused(t, home, true, fx.Waits+" of session "+fx.Sessions["waiting"])
	})
	for shape, want := range map[string]string{"0.7.3": "install 0.7.4 and run its upgrade074", "9.9.9": "does not know"} {
		t.Run("a folder of "+shape, func(t *testing.T) {
			home, _ := folder074(t)
			exec(home, `UPDATE meta SET value = ? WHERE key = ?`, shape, queue.ShapeKey)
			refused(t, home, true, want)
		})
	}
	t.Run("another folder", func(t *testing.T) {
		if err := run(t.TempDir(), true, io.Discard); err == nil || !strings.Contains(err.Error(), "holds no jobs.db") {
			t.Errorf("an empty folder: %v", err)
		}
	})
}

// Whoever archived a session is who removed it.
func TestTheRemovalSaysWho(t *testing.T) {
	t.Parallel()
	home, fx := folder074(t)
	upgraded(t, home)
	var e event.Event
	raw := strings.TrimSuffix(strings.TrimSpace(rows(t, home, "events.db", `SELECT data FROM events WHERE kind = 'session.removed' AND session = ?`, fx.Sessions["archived"])), "|")
	if err := json.Unmarshal([]byte(raw), &e); err != nil || e.By == nil || e.By.Kind != event.ByPerson || e.By.KeyID == "" || e.RemovedWith != "" {
		t.Errorf("session.removed %s (%v), want it by the person's key", raw, err)
	}
}
