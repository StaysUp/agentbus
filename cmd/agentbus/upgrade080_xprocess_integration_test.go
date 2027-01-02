//go:build integration

package main

// The upgrade of the record to 0.8.0 across processes, on records 0.7.8 wrote
// (tools/upgrade080/testdata): this build refuses them in one sentence and writes
// nothing; the program upgrades them; and then every read answers as it did,
// and the runner gives control the turn it had not got.

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
)

// fixture078 unpacks a file of 0.7.8's fixture.
func fixture078(t *testing.T, name string) []byte {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "tools", "upgrade080", "testdata", "v078.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if err != nil {
			t.Fatal(name, err)
		}
		if h.Name == name {
			b, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
	}
}

// buildUpgrade080 builds the program.
func buildUpgrade080(t *testing.T) string {
	t.Helper()
	tool := filepath.Join(t.TempDir(), "upgrade080")
	if out, err := exec.Command("go", "build", "-o", tool, "../../tools/upgrade080").CombinedOutput(); err != nil {
		t.Fatalf("build the program: %v\n%s", err, out)
	}
	return tool
}

// bytesBelow is every file below dir and its bytes.
func bytesBelow(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		out[p] = d.Type().String()
		if d.Type().IsRegular() {
			b, err := os.ReadFile(p)
			out[p] = string(b)
			return err
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return out
}

func sameBytes(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	for p, b := range got {
		if w, ok := want[p]; !ok {
			t.Errorf("%s made %s", what, p)
		} else if w != b {
			t.Errorf("%s changed %s", what, p)
		}
	}
	if len(got) < len(want) {
		t.Errorf("%s left %d files of %d", what, len(got), len(want))
	}
}

func TestXProcAnOlderRecordIsRefusedAndNothingIsWritten(t *testing.T) {
	t.Parallel()
	bin := agentbusBinary(t)
	home, runner := shortHome(t), t.TempDir()
	for p, name := range map[string]string{filepath.Join(home, "events.db"): "control.db", filepath.Join(stateOf(runner), "events.db"): "runner.db"} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, fixture078(t, name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// up with a new data folder, but the runner's record is an older one.
	fresh := shortHome(t)
	env := func(home string) []string {
		return append(ownEnv(t).Environ(), "AGENTBUS_HOME="+home, runnerFolderEnv(runner))
	}
	for _, tc := range []struct {
		home  string
		args  []string
		names []string
	}{
		{home, []string{"up", "-listen", "127.0.0.1:0"}, []string{home, stateOf(runner)}},
		{home, []string{"server", "-listen", "127.0.0.1:0"}, []string{home}},
		{home, []string{"runner", "-server", "http://127.0.0.1:1"}, []string{stateOf(runner)}},
		{home, []string{"record", "compact"}, []string{home}},
		{home, []string{"record", "swap", "-runner"}, []string{stateOf(runner)}},
		{fresh, []string{"up", "-listen", "127.0.0.1:0"}, []string{stateOf(runner)}},
	} {
		what := strings.Join(tc.args[:1], " ")
		before := []map[string]string{bytesBelow(t, home), bytesBelow(t, runner), bytesBelow(t, fresh)}
		cmd := exec.Command(bin, tc.args...)
		cmd.Env = env(tc.home)
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "is from before agentbus 0.8.0: stop agentbus, run upgrade080, which comes with this release") || strings.Count(strings.TrimSpace(string(out)), "\n") != 0 {
			t.Errorf("%s: %v %q, want one sentence that names the program", what, err, out)
		}
		for _, n := range tc.names {
			if real, err := filepath.EvalSymlinks(n); err == nil && !strings.Contains(string(out), n) && !strings.Contains(string(out), real) {
				t.Errorf("%s does not name %s: %s", what, n, out)
			}
		}
		for i, dir := range []string{home, runner, fresh} {
			sameBytes(t, what, bytesBelow(t, dir), before[i])
		}
	}
}

// A data folder from before 0.7.6 has an older record too. Every command names
// 0.7.6 and its upgrade program first, and not upgrade080, which would send the
// person back to 0.7.8, and that one to 0.7.6. Nothing is written.
func TestXProcAFolderFromBefore076NamesItsFirstStep(t *testing.T) {
	t.Parallel()
	bin := agentbusBinary(t)
	home, runner := shortHome(t), t.TempDir()
	if err := os.MkdirAll(stateOf(runner), 0o700); err != nil {
		t.Fatal(err)
	}
	for p, name := range map[string]string{filepath.Join(home, "events.db"): "control.db", filepath.Join(stateOf(runner), "events.db"): "runner.db"} {
		if err := os.WriteFile(p, fixture078(t, name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite", filepath.Join(home, "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	// As a control of 0.7.4 and 0.7.5 left it.
	for _, q := range []string{`PRAGMA journal_mode = WAL`, `CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`, `INSERT INTO meta VALUES ('shape', '0.7.4')`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"up", "-listen", "127.0.0.1:0"},
		{"server", "-listen", "127.0.0.1:0"},
		{"record", "compact"},
		{"record", "swap", "-runner"},
	} {
		what := strings.Join(args, " ")
		before := []map[string]string{bytesBelow(t, home), bytesBelow(t, runner)}
		cmd := exec.Command(bin, args...)
		cmd.Env = append(ownEnv(t).Environ(), "AGENTBUS_HOME="+home, runnerFolderEnv(runner))
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "is from before agentbus 0.7.6: install 0.7.6 first and run its upgrade program, upgrade076") || strings.Contains(string(out), "upgrade080") {
			t.Errorf("%s: %v %q, want 0.7.6 and its program named first", what, err, out)
		}
		for i, dir := range []string{home, runner} {
			sameBytes(t, what, bytesBelow(t, dir), before[i])
		}
	}
}

// Every read of the record answers the same bytes as the commit before the new
// shape did on the same data, as 0.7.8 wrote it:
// sessions, turns, calls and their pieces, context, search, the event pages, the
// stream an export reads, and own replay's histories.
func TestXProcAnUpgradedRecordAnswersAsBefore(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	path := filepath.Join(home, "events.db")
	if err := os.WriteFile(path, fixture078(t, "control.db"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(buildUpgrade080(t), home).CombinedOutput(); err != nil {
		t.Fatalf("the upgrade: %v\n%s", err, out)
	}
	var want struct {
		Last    int64
		Answers map[string]string
	}
	if err := json.Unmarshal(fixture078(t, "answers.json"), &want); err != nil {
		t.Fatal(err)
	}
	got := recordAnswers(t, home, want.Last)
	if len(got) != len(want.Answers) || len(got) < 200 {
		t.Errorf("%d answers, want %d", len(got), len(want.Answers))
	}
	// A page's head says the record's last seq, and a start of a service writes
	// events of its own: that one number, of three pages, is left out.
	last := regexp.MustCompile(`^(200 \{"store":"st_[0-9a-f]+","seq":)[0-9]+`)
	// A turn answers taken since 0.8.3, the time of its turn.taken, just
	// before its machine: a field added, taken out here so every other byte
	// is still the one before.
	taken := regexp.MustCompile(`,"taken":"[0-9T:.Z-]+"(,"machine":)`)
	for k, w := range want.Answers {
		g := taken.ReplaceAllString(got[k], "$1")
		w = withToldIDs(t, k, w)
		if !strings.HasPrefix(k, "the stream") {
			g, w = last.ReplaceAllString(g, "$1"), last.ReplaceAllString(w, "$1")
		}
		if g != w {
			i := 0
			for i < min(len(g), len(w)) && g[i] == w[i] {
				i++
			}
			t.Errorf("%s: from byte %d reads\n%.200s\nwant\n%.200s", k, i, g[max(0, i-60):], w[max(0, i-60):])
		}
	}
}

// withToldIDs is answer, of the read named what, with its events as 0.8.3 sends them: an
// event's id made of another thing's id is its hash (api's toldID), and an event so
// changed has its fields in the order of their names. Every other byte stays.
func withToldIDs(t *testing.T, what, answer string) string {
	t.Helper()
	random := regexp.MustCompile(`^(evt_[0-9a-f]{16}|e-[0-9a-f]{8}-[0-9]+)$`)
	told := func(raw string) string {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &fields); err != nil {
			t.Fatalf("%s: %v in %.200s", what, err, raw)
		}
		changed := false
		tell := func(of map[string]json.RawMessage, name string) {
			var id string
			if of[name] == nil || json.Unmarshal(of[name], &id) != nil || id == "" || random.MatchString(id) {
				return
			}
			sum := sha256.Sum256([]byte(id))
			of[name], changed = json.RawMessage(fmt.Sprintf(`"evt_%x"`, sum[:8])), true
		}
		tell(fields, "id")
		for _, name := range []string{"removed", "put_away", "left_out"} {
			var of map[string]json.RawMessage
			if json.Unmarshal(fields[name], &of) != nil || of["event"] == nil {
				continue
			}
			tell(of, "event")
			fields[name], _ = json.Marshal(of)
		}
		if !changed {
			return raw
		}
		out, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	if strings.HasPrefix(what, "the stream") {
		lines := strings.Split(answer, "\n")
		for i, l := range lines {
			if raw, ok := strings.CutPrefix(l, "data: {"); ok {
				lines[i] = "data: " + told("{"+raw)
			}
		}
		return strings.Join(lines, "\n")
	}
	if path, _, _ := strings.Cut(what, "?"); !strings.HasSuffix(path, "/events") {
		return answer
	}
	var page struct{ Events []json.RawMessage }
	if _, body, _ := strings.Cut(answer, " "); json.Unmarshal([]byte(body), &page) != nil {
		return answer
	}
	for _, e := range page.Events {
		answer = strings.Replace(answer, string(e), told(string(e)), 1)
	}
	return answer
}

// asV078Wrote writes the record at path, which no process holds, again in the
// shape 0.7.8 keeps, from its fixture's tables: what that release would hold.
func asV078Wrote(t *testing.T, path string) {
	t.Helper()
	old := path + ".v078"
	if err := os.WriteFile(old, fixture078(t, "runner.db"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.CheckpointFile(path); err != nil {
		t.Fatal(err)
	}
	from, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer from.Close()
	to, err := sql.Open("sqlite", old)
	if err != nil {
		t.Fatal(err)
	}
	defer to.Close()
	to.SetMaxOpenConns(1)
	do := func(q string, args ...any) {
		t.Helper()
		if _, err := to.Exec(q, args...); err != nil {
			t.Fatal(q, err)
		}
	}
	each := func(q string, row func(scan func(...any) error) error) {
		t.Helper()
		rows, err := from.Query(q)
		if err != nil {
			t.Fatal(q, err)
		}
		defer rows.Close()
		for rows.Next() {
			if err := row(rows.Scan); err != nil {
				t.Fatal(q, err)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(q, err)
		}
	}
	do(`ATTACH DATABASE ? AS cur`, path)
	for _, tb := range []string{"events", "calls", "pieces"} {
		do(`DELETE FROM main.` + tb)
	}
	for _, tb := range []string{"meta", "owner", "replies", "sent_pieces", "piece_aliases", "call_turns", "plan_latest", "consumer_cursors", "parked_events", "left_runs", "runs_below"} {
		do(`DELETE FROM main.` + tb)
		do(`INSERT INTO main.` + tb + ` SELECT * FROM cur.` + tb)
	}
	do(`DETACH DATABASE cur`)
	each(`SELECT seq, session, turn, kind, time, client, data, beside FROM events ORDER BY seq`, func(scan func(...any) error) error {
		var seq, at int64
		var session, turn, kind, client, data string
		var beside []byte
		if err := scan(&seq, &session, &turn, &kind, &at, &client, &data, &beside); err != nil {
			return err
		}
		whole, err := store.UnpackEvent(data, beside)
		do(`INSERT INTO events VALUES(?, ?, ?, ?, ?, ?, ?)`, seq, session, turn, kind, at, client, string(whole))
		return err
	})
	each(`SELECT hash, held, size, bytes, created FROM pieces ORDER BY rowid`, func(scan func(...any) error) error {
		var hash string
		var held int
		var size, created int64
		var kept []byte
		if err := scan(&hash, &held, &size, &kept, &created); err != nil {
			return err
		}
		raw, err := store.UnpackBytes(held, size, kept)
		do(`INSERT INTO pieces(hash, bytes, size, created) VALUES(?, ?, ?, ?)`, hash, raw, size, created)
		return err
	})
	reader := store.NewCallReader(from)
	each(`SELECT exchange, session, vendor, time, size, top, top_list, list FROM calls ORDER BY rowid`, func(scan func(...any) error) error {
		var x, session, vendor string
		var at, size int64
		var top, topList, list []byte
		if err := scan(&x, &session, &vendor, &at, &size, &top, &topList, &list); err != nil {
			return err
		}
		c, err := reader.Read(top, topList, list)
		if err != nil {
			return err
		}
		if len(c.Top) > 0 {
			t.Fatal("a fake agent's call has a large top: write its pieces here too")
		}
		type entry struct {
			H string `json:"h"`
			K string `json:"k"`
			L string `json:"l,omitempty"`
		}
		var es []entry
		for _, p := range c.Pieces {
			es = append(es, entry{p.Hash, p.Kind, p.Label})
		}
		b, err := json.Marshal(es)
		do(`INSERT INTO calls(exchange, session, vendor, time, size, top, pieces) VALUES(?, ?, ?, ?, ?, ?, ?)`, x, session, vendor, at, size, string(c.Skeleton), string(b))
		return err
	})
	do(`PRAGMA wal_checkpoint(TRUNCATE)`)
	to.Close()
	from.Close()
	if err := os.Rename(old, path); err != nil {
		t.Fatal(err)
	}
}

// A turn that ended while control was away is in the runner's record only. The
// record is as 0.7.8 kept it, and is upgraded before the runner starts again:
// control then gets the turn, with every event, call and reply of it.
func TestXProcAnUpgradedRunnerGivesControlItsLastTurn(t *testing.T) {
	t.Parallel()
	v := newXVendor(t)
	x := startServerEnv(t, []string{"AGENTBUS_TEST_UPSTREAM=" + v.srv.URL}, "claude")
	long, _ := json.Marshal(strings.Repeat("output of kiwi\n", 100))
	bodies, _ := json.Marshal(map[string][]string{"*": {xFresh(), xFresh(`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"cat log"}}]}`,
		`{"role":"user","content":[{"tool_use_id":"toolu_1","type":"tool_result","content":`+string(long)+`,"is_error":false}]}`)}})
	release, ran := filepath.Join(t.TempDir(), "go"), filepath.Join(t.TempDir(), "ran")
	x.setAgentEnv("ABTEST_FAKE_BODIES="+string(bodies), "ABTEST_FAKE_WAIT="+release, "ABTEST_FAKE_OUT="+ran)
	home, folder := t.TempDir(), t.TempDir()
	x.startRunnerAt(x.base, "far", home, folder)
	x.waitFolders(1)
	fs := x.folders()
	code, st := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref, "machine": fs[0].Machine, "prompt": "turn one"})
	if code/100 != 2 {
		t.Fatalf("the turn: %d %+v", code, st)
	}
	testwait.ForFile(ran)
	record := filepath.Join(stateOf(home), "events.db")
	x.whileStopped(func() {
		if err := os.WriteFile(release, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		// The turn's end is kept once its record is whole.
		waitFor(t, "the runner keeps the turn's end for control", func() bool {
			ends, _ := filepath.Glob(filepath.Join(stateOf(home), finishesDir, "*.json"))
			return len(ends) == 1
		})
		x.stopRunner("far")
		asV078Wrote(t, record)
		if out, err := exec.Command(buildUpgrade080(t), home).CombinedOutput(); err != nil {
			t.Fatalf("the upgrade: %v\n%s", err, out)
		}
	})
	if code, b := x.get("/api/v0/turns/" + st.Turn); code != 200 || strings.Contains(string(b), `"state":"completed"`) {
		t.Fatalf("control has the turn's end already: %d %s", code, b)
	}
	x.runRunnerAt(x.base, "far", home, folder)
	if state, why := waitEndedState(t, x, st.Turn); state != "completed" {
		t.Fatalf("the turn ended %s (%s), want completed", state, why)
	}
	var calls struct {
		Calls []struct{ Exchange string }
	}
	waitFor(t, "both calls on control, each with its reply", func() bool {
		_, b := x.get("/api/v0/turns/" + st.Turn + "/calls")
		if json.Unmarshal(b, &calls) != nil || len(calls.Calls) != 2 {
			return false
		}
		_, b = x.get("/api/v0/turns/" + st.Turn + "/calls/" + calls.Calls[1].Exchange)
		return strings.Contains(string(b), "output of kiwi") && strings.Contains(string(b), `"reply"`)
	})
}
