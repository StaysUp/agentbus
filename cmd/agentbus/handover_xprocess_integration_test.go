//go:build integration

package main

// A runner that is replaced hands its machine over (#880), across processes:
// control, the old runner and the new one, each a process of its own on the
// same runner folder. (Before, the next runner could start only once the
// old one's longest turn had ended: every new turn on the machine waited for
// it, an hour and a half on 0.7.6.)

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/staysup/agentbus/runner"
)

// handoverRunner is control and runner A, with -finish-within, on three
// folders. A person's turn prompted "ask-<name>" asks, with its own token,
// for a turn prompted <name> (a delegated turn, counted in the machine's
// turns at once), in its own folder's lane. The fake agent holds a turn
// prompted "first" until release exists and one prompted "second" until
// releaseSecond does.
type handoverRunner struct {
	*finishRunner
	folders       []string
	out           string
	releaseSecond string
}

func startHandoverRunner(t *testing.T) *handoverRunner {
	t.Helper()
	dir := t.TempDir()
	h := &handoverRunner{finishRunner: &finishRunner{home: t.TempDir(),
		mark: filepath.Join(dir, "ran"), release: filepath.Join(dir, "release-first")},
		folders: []string{t.TempDir(), t.TempDir(), t.TempDir()}, out: dir,
		releaseSecond: filepath.Join(dir, "release-second")}
	steps := map[string]any{"second": []map[string]string{{"wait": h.releaseSecond}}}
	for _, name := range []string{"first", "second", "third"} {
		steps["ask-"+name] = []map[string]string{{"post": `/api/v0/turns {"agent":"claude","prompt":"` + name + `"}`,
			"out": filepath.Join(dir, "asked-"+name)}}
	}
	b, _ := json.Marshal(steps)
	h.x = startServerEnv(t, nil, "claude")
	h.x.setAgentEnv(`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"handover"}`,
		"ABTEST_FAKE_WAIT_PROMPT=first", "ABTEST_FAKE_WAIT="+h.release, "ABTEST_FAKE_STEPS="+string(b))
	h.x.runnerArgs = []string{"-finish-within", "3h"}
	h.x.startRunnerAt(h.x.base, "far", h.home, h.folders...)
	return h
}

// ask has a person's turn in folder i ask for a turn prompted name, and
// answers the asked turn.
func (h *handoverRunner) ask(t *testing.T, i int, name string) string {
	t.Helper()
	var f xFolder
	for _, g := range h.x.folders() {
		if g.Name == filepath.Base(h.folders[i]) {
			f = g
		}
	}
	code, st := h.x.startTurnX(map[string]any{"agent": "claude", "folder_ref": f.Ref, "machine": f.Machine, "prompt": "ask-" + name})
	if code/100 != 2 || st.Turn == "" {
		t.Fatalf("the asker of %s: %d %+v", name, code, st)
	}
	path := filepath.Join(h.out, "asked-"+name)
	waitFor(t, "the ask for "+name, func() bool { return fileThere(path) })
	_, turn := askedSession(t, path)
	return turn
}

// lane is the machine's delegated lane as GET /api/v0/runners reads it, and
// its runner's id.
func (h *handoverRunner) lane(t *testing.T) (id string, busy, waiting int) {
	t.Helper()
	code, raw := h.x.get("/api/v0/runners")
	var l struct {
		Runners []struct {
			ID        string `json:"id"`
			Delegated struct {
				Busy    int `json:"busy"`
				Waiting int `json:"waiting"`
			} `json:"delegated"`
		} `json:"runners"`
	}
	if code != 200 || json.Unmarshal(raw, &l) != nil || len(l.Runners) != 1 {
		t.Fatalf("runners: %d %s", code, raw)
	}
	r := l.Runners[0]
	return r.ID, r.Delegated.Busy, r.Delegated.Waiting
}

// replace sends runner A SIGTERM, waits until it handed the machine over,
// and starts runner B on the same runner folder.
func (h *handoverRunner) replace(t *testing.T) {
	t.Helper()
	h.term(t)
	// The take lock free is the fact the next runner starts on; the log
	// line says the old runner let it go as it should, with its jobs going on.
	waitFor(t, "the old runner to hand the machine over", func() bool {
		return !held(filepath.Join(stateOf(h.home), runner.TakeLock)) &&
			strings.Contains(h.x.runnerLogOf("far"), "runner.handed running=")
	})
	h.x.runnerHomes["new"] = h.home
	h.x.runRunnerAt(h.x.base, "new", h.home, h.folders...)
}

// After a runner is replaced, the turn it runs finishes on it, as before,
// while new turns start on the next runner at once, up to the machine's
// turns at once, counting the old runner's turn. Each turn runs once, and
// each end reaches control.
func TestXProcNextRunnerStartsWhileTheOldOneFinishes(t *testing.T) {
	t.Parallel() // its own control, runners and data folders
	h := startHandoverRunner(t)
	x := h.x
	id, _, _ := h.lane(t)
	if code, raw := x.do("PUT", "/api/v0/runners/"+id+"/turns-at-once", map[string]any{"turns_at_once": 2}); code != 200 {
		t.Fatalf("set 2 at once: %d %s", code, raw)
	}
	first := h.ask(t, 0, "first")
	waitFor(t, "the first turn to run on the old runner", func() bool { return x.turnState(first) == "working" })
	h.replace(t)
	second := h.ask(t, 1, "second")
	waitFor(t, "the second turn to run on the next runner", func() bool { return x.turnState(second) == "working" })
	if state := x.turnState(first); state != "working" {
		t.Fatalf("the old runner's turn is %s while the next runner runs one, want working", state)
	}
	// Two at once, the old runner's turn counted: a third waits.
	third := h.ask(t, 2, "third")
	if _, busy, waiting := h.lane(t); busy != 2 || waiting != 1 || x.attemptsOf(third) != 0 {
		t.Fatalf("with two turns running on the machine and 2 at once: %d busy, %d waiting, the third has %d attempts; want 2, 1 and 0",
			busy, waiting, x.attemptsOf(third))
	}
	// It waits for a place, not for the runner's replacement, which has
	// started: neither the row nor the turn says finishing (#851). The next
	// runner reported only once the old one stopped reporting (TakeMachine).
	if fin := x.finishingOf(t); fin != nil {
		t.Fatalf("the row reads finishing %+v once the next runner started", fin)
	}
	if reason, why := x.waitOf(t, third); reason != "" {
		t.Fatalf("the turn waiting for a place says %q: %q", reason, why)
	}
	if err := os.WriteFile(h.release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if state, why := waitEndedState(t, x, first); state != "completed" {
		t.Fatalf("the old runner's turn ended %s (%s), want completed", state, why)
	}
	if code := h.gone(t); code != 0 {
		t.Errorf("the old runner exited %d, want 0", code)
	}
	if state, why := waitEndedState(t, x, third); state != "completed" {
		t.Fatalf("the third turn ended %s (%s), want completed on the next runner", state, why)
	}
	if err := os.WriteFile(h.releaseSecond, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if state, why := waitEndedState(t, x, second); state != "completed" {
		t.Fatalf("the second turn ended %s (%s), want completed", state, why)
	}
	for _, turn := range []string{first, second, third} {
		if n := x.attemptsOf(turn); n != 1 {
			t.Fatalf("turn %s has %d attempts, want 1", turn, n)
		}
	}
	if fin := x.finishingOf(t); fin != nil {
		t.Fatalf("the next runner's row reads finishing %+v", fin)
	}
}

// A session's next turn on the next runner reads a history that has the
// session's last turn whole, though that turn ran on the old runner, which
// still holds its last events: a proxy in front of control answers the old
// runner's batches with a call's events with a 502 of its own, as while
// control restarts, so the old runner's outbox keeps them past the turn's
// finish (control still takes a call's events then: jobs/record.go, late).
// The old runner, which still runs another turn, sends them once the next
// turn waits for it, and the next turn starts only once control holds them.
// (Without the wait, the next runner read its history from control at once,
// and the call's events came after.)
func TestXProcNextTurnOnTheNextRunnerWaitsForTheOldOnesEvents(t *testing.T) {
	t.Parallel() // its own control, runners and data folders
	dir := t.TempDir()
	home, session, hold := t.TempDir(), t.TempDir(), t.TempDir()
	release := filepath.Join(dir, "release")
	x := startServerEnv(t, nil, "claude")
	x.setAgentEnv(`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"waits"}`,
		"ABTEST_FAKE_CALL=1", "ABTEST_FAKE_WAIT_PROMPT=hold", "ABTEST_FAKE_WAIT="+release)
	t.Cleanup(func() { os.WriteFile(release, nil, 0o600) })
	aCall := regexp.MustCompile(`"exchange":"[^"]`) // an event of a call
	var refusing atomic.Bool
	refusing.Store(true)
	u := mustURL(x.base)
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(u) }, FlushInterval: -1}
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if refusing.Load() && r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/record") {
			b, _ := io.ReadAll(r.Body)
			if aCall.Match(b) {
				http.Error(w, "Bad Gateway", http.StatusBadGateway)
				return
			}
			r.Body = io.NopCloser(strings.NewReader(string(b)))
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)
	x.runnerArgs = []string{"-finish-within", "3h"}
	x.startRunnerAt(front.URL, "far", home, session, hold)
	folder := func(path string) xFolder {
		for _, f := range x.folders() {
			if f.Name == filepath.Base(path) {
				return f
			}
		}
		t.Fatalf("no folder %s", path)
		return xFolder{}
	}
	start := func(body map[string]any) turnStart {
		t.Helper()
		code, st := x.startTurnX(body)
		if code/100 != 2 || st.Turn == "" {
			t.Fatalf("start %v: %d %+v", body, code, st)
		}
		return st
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(x.serverHome, "events.db")+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	calls := func(turn string) (n int, seq int64) {
		var last sql.NullInt64
		if err := db.QueryRow(`SELECT COUNT(*), MAX(seq) FROM events WHERE turn = ? AND COALESCE(json_extract(data, '$.exchange'), '') != ''`, turn).Scan(&n, &last); err != nil {
			t.Fatal(err)
		}
		return n, last.Int64
	}
	// The old runner runs a turn that holds it, and the session's first
	// turn, whose call's events it keeps in its outbox.
	h := folder(hold)
	holding := start(map[string]any{"agent": "claude", "folder_ref": h.Ref, "machine": h.Machine, "prompt": "hold"})
	s := folder(session)
	first := start(map[string]any{"agent": "claude", "folder_ref": s.Ref, "machine": s.Machine, "prompt": "hello"})
	if state, why := waitEndedState(t, x, first.Turn); state != "completed" {
		t.Fatalf("the session's first turn ended %s (%s)", state, why)
	}
	if n, _ := calls(first.Turn); n != 0 {
		t.Fatalf("control holds %d of the first turn's call events before the proxy lets them through, want 0", n)
	}
	x.runnerCmd(t, "far").Process.Signal(syscall.SIGTERM)
	waitFor(t, "the old runner to hand the machine over", func() bool {
		return !held(filepath.Join(stateOf(home), runner.TakeLock)) &&
			strings.Contains(x.runnerLogOf("far"), "runner.handed running=")
	})
	x.runnerHomes["new"] = home
	x.runRunnerAt(x.base, "new", home, session, hold)
	next := start(map[string]any{"session": first.Session, "agent": "claude", "prompt": "again"})
	waitFor(t, "the next turn to wait for the old runner's slot, or to end", func() bool {
		st := x.turnState(next.Turn)
		return strings.Contains(x.runnerLogOf("far"), "outbox.flush_waits job=") || st == "completed" || st == "failed"
	})
	refusing.Store(false)
	if state, why := waitEndedState(t, x, next.Turn); state != "completed" {
		t.Fatalf("the next turn ended %s (%s), want completed", state, why)
	}
	var ended int64
	waitFor(t, "control to hold the first turn's call events", func() bool {
		n, seq := calls(first.Turn)
		ended = seq
		return n > 0
	})
	// The next turn's run.started is the runner's, sent once the turn's
	// setup read its history (control wrote its turn.started when it was
	// asked).
	var began sql.NullInt64
	if err := db.QueryRow(`SELECT MIN(seq) FROM events WHERE turn = ? AND kind = 'run.started'`, next.Turn).Scan(&began); err != nil || !began.Valid {
		t.Fatalf("the next turn's run.started: %v", err)
	}
	if ended > began.Int64 {
		t.Fatalf("control stored the first turn's call events (up to seq %d) after the next turn's run started (seq %d): the next turn read a history without them", ended, began.Int64)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if state, why := waitEndedState(t, x, holding.Turn); state != "completed" {
		t.Fatalf("the old runner's turn ended %s (%s), want completed", state, why)
	}
}
