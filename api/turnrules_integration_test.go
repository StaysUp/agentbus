//go:build integration

package api

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/settings/settingstest"
	"github.com/staysup/agentbus/store"
)

// The rules a turn ran under are on the turn itself: GET /api/v0/turns and
// GET /api/v0/turns/{id} carry the rules_version its turn.started records,
// so one read of a turn says what it ran under, without the event log.
func TestTurnRoutesCarryItsRulesVersion(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), settings.DBFile)
	db, err := settings.OpenDB(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	settingstest.Set(t, path, `{"home_files":["~/one"]}`)
	wire := func(agent, baseURL string, _ run.Access) (run.Launch, error) {
		return run.Launch{Path: "/bin/sh", Args: []string{"-c", "exit 0", "sh"}}, nil
	}
	e := stackEnv(t, stack{wire: wire, settings: db})
	sess := e.newSession(t, t.TempDir(), false)
	code, out := asTok(t, e, token, "POST", "/api/v0/turns", `{"session":"`+sess+`","agent":"claude","prompt":"hello"}`)
	var started Started
	if code != 202 || json.Unmarshal([]byte(out), &started) != nil {
		t.Fatalf("start: %d %s", code, out)
	}
	waitRunEnded(t, e.store, started.Session)

	// The version the turn's own turn.started records.
	want := ""
	recs, err := e.store.After(0, store.Filter{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		var ev event.Event
		if json.Unmarshal(r.Data, &ev) == nil && ev.Kind == event.TurnStarted && ev.Turn == started.Turn {
			want = ev.RulesVersion
		}
	}
	if want == "" {
		t.Fatal("the turn.started names no rules_version")
	}

	// The list, and the single turn, carry the same one.
	code, out = asTok(t, e, token, "GET", "/api/v0/turns?session="+started.Session, "")
	if code != 200 {
		t.Fatalf("list: %d %s", code, out)
	}
	var list TurnList
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, x := range list.Turns {
		if x.ID != started.Turn {
			continue
		}
		found = true
		if x.RulesVersion != want {
			t.Errorf("GET /api/v0/turns rules_version %q, want %q", x.RulesVersion, want)
		}
	}
	if !found {
		t.Fatalf("the turn is not in its session's list: %s", out)
	}

	code, out = asTok(t, e, token, "GET", "/api/v0/turns/"+started.Turn, "")
	if code != 200 {
		t.Fatalf("turn: %d %s", code, out)
	}
	var one OneTurn
	if err := json.Unmarshal([]byte(out), &one); err != nil {
		t.Fatal(err)
	}
	if one.Turn.RulesVersion != want {
		t.Errorf("GET /api/v0/turns/{id} rules_version %q, want %q", one.Turn.RulesVersion, want)
	}
}
