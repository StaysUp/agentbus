package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// v082 is a data folder agentbus 0.8.2 wrote (testdata/makefixture.sh): the agents
// Builder, with two texts, Coder, with one, Plain, with none, and Gone, removed,
// with one.
func v082(t *testing.T) string {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "v082.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if err == io.EOF {
			return dir
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, filepath.Base(h.Name)), b, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

var at = time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)

func upgradeOf(home string) (*upgrade, *bytes.Buffer) {
	out := &bytes.Buffer{}
	return &upgrade{home: home, out: out, now: func() time.Time { return at }}, out
}

// was are the texts 0.8.2 kept, by agent.
var was = map[string]map[string]string{
	"Builder": {"CLAUDE.md": "Run the tests.\n", "memory/notes.md": "Ünicode <notes>.\n"},
	"Coder":   {"AGENTS.md": "Run the tests.\n"},
	"Plain":   {},
}

// rows are the agents' rows, by name.
func rows(t *testing.T, home string) map[string]string {
	t.Helper()
	db, err := queue.OpenFile(filepath.Join(home, "jobs.db"), true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	all, err := db.Query(`SELECT json_extract(data, '$.name'), data FROM agents`)
	if err != nil {
		t.Fatal(err)
	}
	defer all.Close()
	out := map[string]string{}
	for all.Next() {
		var name, data string
		if err := all.Scan(&name, &data); err != nil {
			t.Fatal(err)
		}
		out[name] = data
	}
	return out
}

// files are the files of every agent as control reads them, by agent and path, with
// the versions the agents are at.
func files(t *testing.T, home string) (map[string]map[string]string, map[string]int64) {
	t.Helper()
	q, err := queue.Open(filepath.Join(home, "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	s, err := agents.Open(q, event.Owner{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	disk, done, err := openStore(home)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	out, at := map[string]map[string]string{}, map[string]int64{}
	for _, a := range s.List() {
		out[a.Name], at[a.Name] = map[string]string{}, a.Version
		for p, f := range a.Files {
			b, err := disk.Read(context.Background(), f.Hash)
			if err != nil || int64(len(b)) != f.Size {
				t.Errorf("%s of %s: %d bytes, %v", p, a.Name, len(b), err)
			}
			out[a.Name][p] = string(b)
		}
	}
	return out, at
}

func sameFiles(t *testing.T, got map[string]map[string]string) {
	t.Helper()
	if !maps.EqualFunc(got, was, maps.Equal[map[string]string, map[string]string]) {
		t.Errorf("the agents' files are %q, want %q", got, was)
	}
}

func copies(t *testing.T, home string) []string {
	t.Helper()
	c, err := filepath.Glob(filepath.Join(home, "jobs.db.before-0.8.3-*"))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Each text is a file of its agent's, with the same bytes, the agent is one version
// on, and the record is owed the change. Another agent's row, and a removed
// one's, is as it was. The copy holds every row as it was. No text is printed. The
// second run changes nothing.
func TestTextsBecomeFiles(t *testing.T) {
	home := v082(t)
	before := rows(t, home)
	u, out := upgradeOf(home)
	if err := u.run(); err != nil {
		t.Fatal(err)
	}
	saved := copies(t, home)
	if len(saved) != 1 || !strings.Contains(out.String(), "Copied jobs.db to "+saved[0]+".") {
		t.Fatalf("the copies are %q, and it said:\n%s", saved, out)
	}
	for _, want := range []string{"\n\"Builder\" (a_", "): 2 files.\n\"Coder\" (a_", "): 1 file.\nDone: 3 files of 2 agents. Start agentbus again.\n", "1 agent with texts was removed before: left as they are.\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	for _, text := range []string{"Run the tests", "notes>", "Gone rules"} {
		if strings.Contains(out.String(), text) {
			t.Errorf("it printed the text %q", text)
		}
	}
	after := rows(t, home)
	if after["Plain"] != before["Plain"] || after["Gone"] != before["Gone"] {
		t.Error("the row of an agent with no text, or of a removed one, was changed")
	}
	// But for its files and when it was changed, an agent's row is the same.
	for _, name := range []string{"Builder", "Coder"} {
		var a, b map[string]any
		if json.Unmarshal([]byte(before[name]), &a) != nil || json.Unmarshal([]byte(after[name]), &b) != nil {
			t.Fatal(name)
		}
		if _, ok := b["memory"]; ok || b["files"] == nil || b["updated"] != "2027-01-02T03:04:05Z" {
			t.Errorf("%s: %s", name, after[name])
		}
		for _, k := range []string{"memory", "files", "updated"} {
			delete(a, k)
			delete(b, k)
		}
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		if string(x) != string(y) {
			t.Errorf("%s is %s, was %s", name, y, x)
		}
	}
	dir := t.TempDir()
	if err := os.Link(saved[0], filepath.Join(dir, "jobs.db")); err != nil {
		t.Fatal(err)
	}
	if got := rows(t, dir); !maps.Equal(got, before) {
		t.Errorf("the copy holds %q, want %q", got, before)
	}
	db, err := queue.OpenFile(filepath.Join(home, "jobs.db"), true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM agent_changes WHERE due > 0 AND keys = '["' || id || '"]' OR due > 0 AND keys LIKE '%.files"]'`).Scan(&n); err != nil || n != 2 {
		t.Errorf("%d changes are due for the record, %v, want 2", n, err)
	}

	again, said := upgradeOf(home)
	if err := again.run(); err != nil || !strings.Contains(said.String(), "Nothing was changed.") {
		t.Errorf("the second run: %v\n%s", err, said)
	}
	if got := rows(t, home); !maps.Equal(got, after) || len(copies(t, home)) != 1 {
		t.Error("the second run changed something")
	}
	got, versions := files(t, home)
	sameFiles(t, got)
	if want := map[string]int64{"Builder": 1, "Coder": 1, "Plain": 0}; !maps.Equal(versions, want) {
		t.Errorf("the agents are at %v, want %v", versions, want)
	}
}

// A stop at any step leaves every agent's row as it was. The next run starts from the
// beginning: it makes a file of every text, and the copy it names as the way back
// holds every row as 0.8.2 wrote it. The stopped run's copy stays, whole too.
func TestStoppedAtEachStep(t *testing.T) {
	stopped := errors.New("stopped by a test")
	for _, c := range []struct {
		step   string
		nth    int
		copies int
	}{{"copy", 1, 0}, {"store", 1, 1}, {"store", 2, 1}, {"open", 1, 1}, {"rows", 1, 1}} {
		t.Run(c.step+strconv.Itoa(c.nth), func(t *testing.T) {
			home := v082(t)
			before := rows(t, home)
			u, _ := upgradeOf(home)
			n := 0
			u.at = func(step string) error {
				if step == c.step {
					if n++; n == c.nth {
						return stopped
					}
				}
				return nil
			}
			if err := u.run(); !errors.Is(err, stopped) {
				t.Fatalf("the run: %v", err)
			}
			if !maps.Equal(rows(t, home), before) || len(copies(t, home)) != c.copies {
				t.Fatalf("after the stop: %d copies, and rows %q", len(copies(t, home)), rows(t, home))
			}
			u, out := upgradeOf(home)
			u.now = func() time.Time { return at.Add(time.Second) }
			if err := u.run(); err != nil || !strings.Contains(out.String(), "Done: 3 files of 2 agents.") {
				t.Fatalf("the second run: %v\n%s", err, out)
			}
			got, versions := files(t, home)
			sameFiles(t, got)
			if versions["Builder"] != 1 || versions["Coder"] != 1 {
				t.Errorf("the agents are at %v", versions)
			}
			all := copies(t, home)
			if len(all) != c.copies+1 || !strings.Contains(out.String(), "Copy "+all[len(all)-1]+" to jobs.db") {
				t.Errorf("the copies are %q, and it said:\n%s", all, out)
			}
			for _, saved := range all {
				dir := t.TempDir()
				if err := os.Link(saved, filepath.Join(dir, "jobs.db")); err != nil {
					t.Fatal(err)
				}
				if !maps.Equal(rows(t, dir), before) {
					t.Errorf("the copy %s is not whole", filepath.Base(saved))
				}
			}
		})
	}
}

// 0.8.2 took two paths that one disk may take for one file, and a path that is
// another's folder. 0.8.3 refuses both. The program names each such text by its agent
// and path, and ends with an error. Nothing at all is changed, so 0.8.2 starts on
// the folder still.
func TestATextThatCannotBeAFile(t *testing.T) {
	for name, c := range map[string]struct{ set, path string }{
		"case":   {`json_set(data, '$.memory."claude.md"', 'MARK')`, `"claude.md"`},
		"folder": {`json_set(data, '$.memory."memory/notes.md/more.md"', 'MARK')`, `"memory/notes.md/more.md"`},
	} {
		t.Run(name, func(t *testing.T) {
			home := v082(t)
			db, err := queue.OpenFile(filepath.Join(home, "jobs.db"), false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(`UPDATE agents SET data = ` + c.set + ` WHERE json_extract(data, '$.name') = 'Builder'`); err != nil {
				t.Fatal(err)
			}
			db.Close()
			before := rows(t, home)
			u, out := upgradeOf(home)
			err = u.run()
			if err == nil || !strings.Contains(err.Error(), "\n  \"Builder\" (a_") || !strings.Contains(err.Error(), "), "+c.path+": ") || strings.Count(err.Error(), "\n") != 2 {
				t.Fatalf("the run: %v", err)
			}
			if strings.Contains(err.Error()+out.String(), "MARK") {
				t.Error("it printed the text")
			}
			if !maps.Equal(rows(t, home), before) || len(copies(t, home)) != 0 {
				t.Error("it changed the folder")
			}
			if _, err := os.Stat(filepath.Join(home, filesDir)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("it made the file store: %v", err)
			}
		})
	}
}

// It refuses while agentbus holds the folder, a folder that is none, and one of an
// older shape, and writes nothing.
func TestRefusals(t *testing.T) {
	held := v082(t)
	l, err := os.OpenFile(filepath.Join(held, "events.db.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := syscall.Flock(int(l.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	older := v082(t)
	db, err := queue.OpenFile(filepath.Join(older, "jobs.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE meta SET value = '0.7.4' WHERE key = 'shape'`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	for home, want := range map[string]string{held: "agentbus is running on this data folder", t.TempDir(): "holds no jobs.db", older: "not of agentbus 0.8"} {
		u, _ := upgradeOf(home)
		if err := u.run(); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "Nothing was changed") {
			t.Errorf("%v, want %q", err, want)
		}
		if got := copies(t, home); len(got) != 0 {
			t.Errorf("%s: it made %q", want, got)
		}
	}
	if !slices.Contains(slices.Collect(maps.Keys(rows(t, held))), "Builder") {
		t.Error("the folder in use was changed")
	}
}
