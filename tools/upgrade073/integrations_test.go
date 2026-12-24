package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/integration"
	"github.com/staysup/agentbus/queue"
)

// aFile is an integrations.json as the builds of main wrote it.
const aFile = `{
  "integrations": [
    {"name": "gh", "secret": "integration/gh", "secret_version": "0123456789abcdef", "git": {"endpoint": "https://git.example", "user": "x"}, "from": {"package": "gh", "version": 4}, "added": "2026-12-23T10:00:00Z"},
    {"name": "own", "secret": "integration/own", "secret_version": "0123456789abcdef", "git": {"endpoint": "https://own.example", "user": "x"}, "added": "2026-12-23T11:00:00Z"}
  ]
}`

func writeIntegrationsFile(t *testing.T, home, text string) string {
	t.Helper()
	path := filepath.Join(home, queue.IntegrationsFilePath)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The integrations of a build of main come in, with no address and bound to no
// secret; one made from no package is named, and can be removed. So on
// a folder of 0.7.1 and on one that has the shape already and no table for them.
// The file stays, the record is told nothing again, and a second run changes
// nothing.
func TestIntegrationsOfABuildOfMainComeIn(t *testing.T) {
	t.Parallel()
	for name, shaped := range map[string]bool{"from 0.7.1": false, "of this shape": true} {
		t.Run(name, func(t *testing.T) {
			home, _ := folder071(t)
			jobs := filepath.Join(home, "jobs.db")
			if shaped {
				upgraded(t, home)
				if q, err := queue.Open(jobs, nil, "own_0123456789abcdef"); err != nil {
					t.Fatal(err)
				} else {
					q.Close()
				}
				change(t, home, `DROP TABLE integrations`, `DROP TABLE integration_changes`)
			}
			path := writeIntegrationsFile(t, home, aFile)
			if out := upgraded(t, home); !strings.Contains(out, "Brought 2 integrations") || !strings.Contains(out, "own was made from no package") || !strings.Contains(out, "Set the secret integration/gh again") {
				t.Fatalf("it says %q", out)
			}
			if b, err := os.ReadFile(path); err != nil || string(b) != aFile {
				t.Fatalf("the file changed: %v", err)
			}
			once := dump(t, jobs)
			if out := upgraded(t, home); !strings.Contains(out, "Nothing was changed") || dump(t, jobs) != once {
				t.Errorf("the second run says %q", out)
			}
			q := openQueue(t, home)
			s, err := integration.Open(q, func(name string) (integration.Record, bool) {
				return integration.Record{Name: name, Secret: "integration/" + name, Git: &integration.Git{Endpoint: "https://bundled.example"}}, name == "gh"
			})
			if err != nil {
				t.Fatal(err)
			}
			gh, _ := s.Get("gh")
			own, _ := s.Get("own")
			if len(s.List()) != 2 || !own.Gone() || own.Secret != "integration/own" || own.SecretVersion != "" || strings.Contains(once, "own.example") || gh.SecretVersion != "" || gh.From == nil || gh.From.Version != 4 || gh.Git == nil || gh.Git.Endpoint != "https://bundled.example" || strings.Contains(once, "git.example") || !gh.Added.Equal(time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)) {
				t.Errorf("kept %+v", s.List())
			}
			facts, err := q.DueFacts(1000)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range facts {
				if d.What == queue.DueIntegrationChanged {
					t.Errorf("due again: %+v", d.Integration)
				}
			}
		})
	}
}

// A file that cannot be read changes nothing and says what to do, and so does a
// stop before any one write. A file that changed since brings in what jobs.db
// does not have, and leaves what it has: one whose secret was set since, too.
func TestIntegrationsThatCannotComeInChangeNothing(t *testing.T) {
	t.Parallel()
	home, _ := folder071(t)
	upgraded(t, home)
	jobs := filepath.Join(home, "jobs.db")
	before := dump(t, jobs)
	writeIntegrationsFile(t, home, "{not json")
	if err := run(home, io.Discard); err == nil || !strings.Contains(err.Error(), "move that file out of the data folder") {
		t.Errorf("a damaged file: %v", err)
	}
	writeIntegrationsFile(t, home, aFile)
	for at := 1; ; at++ {
		err := (&upgrade{home: home, out: io.Discard, stopAt: at, clock: clock.Now}).run()
		if err == nil {
			if at != 5 { // the tables, two rows and the mark
				t.Errorf("%d writes, want 4", at-1)
			}
			break
		}
		if !errors.Is(err, errStopped) || dump(t, jobs) != before {
			t.Fatalf("stopped before write %d: %v, or jobs.db changed", at, err)
		}
	}
	row := func(name string) (data string) {
		t.Helper()
		db, err := queue.OpenFile(jobs, true)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.QueryRow(`SELECT data FROM integrations WHERE name = ?`, name).Scan(&data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	change(t, home, `UPDATE integrations SET data = json_set(data, '$.secret_version', 'fedcba9876543210') WHERE name = 'gh'`)
	kept := row("gh")
	writeIntegrationsFile(t, home, strings.Replace(aFile, `"name": "own"`, `"name": "third"`, 1))
	if out := upgraded(t, home); !strings.Contains(out, "Brought 1 integrations") || !strings.Contains(out, "has the integration gh already") || row("gh") != kept || row("third") == "" || row("own") == "" {
		t.Errorf("a changed file: it says %q, gh is %s", out, row("gh"))
	}
}
