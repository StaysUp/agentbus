package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/settings"
)

// settingsVersionOf is an answer's Settings-Version, or fails the test when
// it has none.
func settingsVersionOf(t *testing.T, resp *http.Response) int64 {
	t.Helper()
	h := resp.Header.Get(SettingsVersionHeader)
	n, err := strconv.ParseInt(h, 10, 64)
	if err != nil {
		t.Fatalf("%s %s: Settings-Version %q", resp.Request.Method, resp.Request.URL.Path, h)
	}
	return n
}

// Every answer of the policy carries the settings
// version its value belongs to. Writes move it up by one each; a write that
// changes nothing answers the current one, and makes no new one.
func TestSettingsVersionOnAnswers(t *testing.T) {
	t.Parallel()
	e, _ := settingsEnv(t)

	resp, _ := send(t, e, "GET", "/api/v0/settings/permissions", "", "")
	if got := settingsVersionOf(t, resp); got != 0 {
		t.Fatalf("GET policy on a new database: %d, want 0", got)
	}

	resp, out := send(t, e, "PUT", "/api/v0/settings/permissions", "*", `{"forbid":["git push"]}`)
	if resp.StatusCode != 200 {
		t.Fatalf("PUT policy: %d %s", resp.StatusCode, out)
	}
	v1 := settingsVersionOf(t, resp)
	resp, out = send(t, e, "PATCH", "/api/v0/settings/permissions", "*", `{"ask":["one"]}`)
	if resp.StatusCode != 200 {
		t.Fatalf("PATCH ask: %d %s", resp.StatusCode, out)
	}
	v2 := settingsVersionOf(t, resp)
	resp, out = send(t, e, "PATCH", "/api/v0/settings/permissions", "*", `{"context":{"history_budget":0.3}}`)
	if resp.StatusCode != 200 {
		t.Fatalf("PATCH policy: %d %s", resp.StatusCode, out)
	}
	v3 := settingsVersionOf(t, resp)
	if v1 != 1 || v2 != 2 || v3 != 3 {
		t.Fatalf("three writes answered %d, %d, %d; want 1, 2, 3", v1, v2, v3)
	}

	// Writes that change nothing answer the current version and make none.
	for _, w := range []struct{ method, path, body string }{
		{"PATCH", "/api/v0/settings/permissions", `{"ask":["one"]}`},
		{"PATCH", "/api/v0/settings/permissions", `{"context":{"history_budget":0.3}}`},
	} {
		resp, out := send(t, e, w.method, w.path, "*", w.body)
		if resp.StatusCode != 200 {
			t.Fatalf("%s %s that changes nothing: %d %s", w.method, w.path, resp.StatusCode, out)
		}
		if got := settingsVersionOf(t, resp); got != v3 {
			t.Errorf("%s %s that changes nothing: %d, want %d", w.method, w.path, got, v3)
		}
	}
	// The same PUT of the policy, whole: also no change.
	resp, _ = send(t, e, "GET", "/api/v0/settings/permissions", "", "")
	if got := settingsVersionOf(t, resp); got != v3 {
		t.Fatalf("GET policy: %d, want %d", got, v3)
	}
	_, cur := send(t, e, "GET", "/api/v0/settings/permissions", "", "")
	if resp, out := send(t, e, "PUT", "/api/v0/settings/permissions", "*", cur); resp.StatusCode != 200 || settingsVersionOf(t, resp) != v3 {
		t.Errorf("PUT of the same policy: %d %s, Settings-Version %q, want %d", resp.StatusCode, out, resp.Header.Get(SettingsVersionHeader), v3)
	}
	resp, _ = send(t, e, "GET", "/api/v0/settings", "", "")
	if got := settingsVersionOf(t, resp); got != v3 {
		t.Errorf("GET settings: %d, want %d", got, v3)
	}

	// A refused write sends none.
	resp, _ = send(t, e, "PATCH", "/api/v0/settings/permissions", `"stale"`, `{"ask":["two"]}`)
	if resp.StatusCode != 412 || resp.Header.Get(SettingsVersionHeader) != "" {
		t.Errorf("a refused write: %d, Settings-Version %q", resp.StatusCode, resp.Header.Get(SettingsVersionHeader))
	}
}

// The value and the settings version of an answer come from one read: while
// another client writes, every rule a GET answers comes with the version
// the write of that rule made. Read one after the other, a write landing
// between the two reads pairs a rule with the next write's version.
func TestSettingsVersionReadWithValue(t *testing.T) {
	t.Parallel()
	e, _ := settingsEnv(t)
	const writes = 150

	// made[text] is the settings version the write of text answered.
	var mu sync.Mutex
	made := map[string]int64{"": 0}
	type seen struct {
		text string
		rev  int64
	}
	var reads []seen
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer close(done)
		for i := 1; i <= writes; i++ {
			text := fmt.Sprintf("w%d", i)
			resp, out := send(t, e, "PUT", "/api/v0/settings/permissions", "*", `{"forbid":["`+text+`"]}`)
			if resp.StatusCode != 200 {
				t.Errorf("PUT %s: %d %s", text, resp.StatusCode, out)
				return
			}
			rev, err := strconv.ParseInt(resp.Header.Get(SettingsVersionHeader), 10, 64)
			if err != nil {
				t.Errorf("PUT %s: Settings-Version %q", text, resp.Header.Get(SettingsVersionHeader))
				return
			}
			mu.Lock()
			made[text] = rev
			mu.Unlock()
		}
	}()
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
			}
			resp, out := send(t, e, "GET", "/api/v0/settings/permissions", "", "")
			var got settings.Policy
			if resp.StatusCode != 200 || json.Unmarshal([]byte(out), &got) != nil {
				t.Errorf("GET: %d %s", resp.StatusCode, out)
				return
			}
			rev, err := strconv.ParseInt(resp.Header.Get(SettingsVersionHeader), 10, 64)
			if err != nil {
				t.Errorf("GET: Settings-Version %q", resp.Header.Get(SettingsVersionHeader))
				return
			}
			reads = append(reads, seen{strings.Join(got.Forbid, ","), rev})
		}
	}()
	wg.Wait()
	if len(reads) == 0 {
		t.Fatal("no GET ran")
	}
	for _, r := range reads {
		if want, ok := made[r.text]; !ok || r.rev != want {
			t.Fatalf("GET answered %q at settings version %d; its write made %d (known %v)", r.text, r.rev, want, ok)
		}
	}
	t.Logf("%d reads checked", len(reads))
}

// writesAround is a settings database that another writer changes right
// before and right after each read of the policy, each a new settings version. state[v]
// is the rule the database held at settings version v.
type writesAround struct {
	*settings.DB
	t     *testing.T
	n     int
	state map[int64]string
}

func (w *writesAround) write() {
	w.t.Helper()
	w.n++
	rule := fmt.Sprintf("x%d", w.n)
	_, _, rev, err := w.DB.SetPolicyAt(settings.Policy{Forbid: []string{rule}}, settings.Any)
	if err != nil {
		w.t.Fatal(err)
	}
	w.state[rev] = rule
}

func (w *writesAround) Policy() (settings.Policy, settings.Version, error) {
	w.write()
	defer w.write()
	return w.DB.Policy()
}

func (w *writesAround) PolicyAt() (settings.Policy, settings.Version, int64, error) {
	w.write()
	defer w.write()
	return w.DB.PolicyAt()
}

// The value and the settings version of an answer come from one read. With
// a write right before and right after every read of a value, an answer
// that read the version on its own, before or after the value, pairs the
// value with a version that did not hold it.
func TestSettingsVersionOneRead(t *testing.T) {
	t.Parallel()
	var w *writesAround
	e, _ := settingsEnvWith(t, func(db *settings.DB) settings.Store {
		w = &writesAround{DB: db, t: t, state: map[int64]string{0: ""}}
		return w
	})

	for range 3 {
		resp, out := send(t, e, "GET", "/api/v0/settings/permissions", "", "")
		var p settings.Policy
		if resp.StatusCode != 200 || json.Unmarshal([]byte(out), &p) != nil {
			t.Fatalf("GET policy: %d %s", resp.StatusCode, out)
		}
		rev, got := settingsVersionOf(t, resp), strings.Join(p.Forbid, ",")
		if held, ok := w.state[rev]; !ok || held != got {
			t.Fatalf("GET policy answered %q at settings version %d, which held %q", got, rev, held)
		}
	}
}
