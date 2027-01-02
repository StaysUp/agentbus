package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// failingSight is an env whose keys can be read, and whose queue, of which sight reads who
// made what and the keys' names, cannot: and callers whose lines name things by name, one
// that is asked who made a thing and one that is not.
func failingSight(t *testing.T) (x *makerEnv, askers map[string]string) {
	t.Helper()
	x = newMakerEnv(t)
	a := x.alice
	left := []string{"Agent::" + a.agentName, "Automation::" + a.autoName, "Key::" + a.key.Name}
	var own, tree []policy.Rule
	for _, l := range policy.Levels() {
		own = append(own, policy.Rule{Action: l.String()})
		tree = append(tree, policy.Rule{Action: l.String(), On: "Tree::" + a.key.ID, Except: left})
	}
	tree = append(tree, own...)
	b, _ := json.Marshal(policy.Spec{Allow: tree})
	askers = map[string]string{"a key": a.key.Key, "a key with a tree": keyWith(t, x.env, token, "but", `"policy":`+string(b)).Key, "a turn": "tok_" + x.painter.Turn, "the root with a line": token}
	lines := policy.Root()
	lines.Forbid = append(lines.Forbid, policy.Rule{Action: "getKey", On: "Key::" + x.bob.key.Name})
	x.lines(t, x.keyID(t), lines)
	unread, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if err := unread.Close(); err != nil {
		t.Fatal(err)
	}
	x.api.cfg.Queue = unread
	return x, askers
}

// Once a read of who made something, or of its name, has failed, what was decided by it is
// not answered: on every route of the table the answer is 500, whatever the route does with
// the failure, and however it writes.
func TestNoAnswerIsSentOnceSightHasFailed(t *testing.T) {
	x, askers := failingSight(t)
	var c *caller
	x.api.beforeServe = func(r *http.Request) { c = callerOf(r) }
	failed := map[string]bool{}
	for who, bearer := range askers {
		for _, rt := range routes {
			if rt.public || rt.self || rt.op == "streamEvents" {
				continue
			}
			c = nil
			id, _ := thingOf(rt, x.alice)
			code, raw := with(t, x.env, bearer, rt.method, pathOf(rt, id), bodyFor(rt))
			failed[rt.op] = failed[rt.op] || code >= http.StatusInternalServerError
			if c == nil || c.failed() == nil {
				continue // the door answered, or nothing was asked that failed
			}
			if code < http.StatusInternalServerError {
				t.Errorf("%s: %s %s: %d %.200s", who, rt.method, rt.path, code, raw)
			}
		}
	}
	for _, op := range []string{"listKeys", "listAgents", "listSessions", "listTurns", "listAutomations", "listCosts"} {
		if !failed[op] {
			t.Errorf("%s is answered, whoever asks", op)
		}
	}
	if code, raw := with(t, x.env, token, "GET", "/api/v0/keys", ""); code != http.StatusInternalServerError {
		t.Errorf("the keys are listed with a line on a name that could not be read: %d %.300s", code, raw)
	}
}

// Nor does a stream leave out what it could not ask about and go on: it ends, so that its
// reader comes back to where it was.
func TestAStreamEndsOnceSightHasFailed(t *testing.T) {
	x, _ := failingSight(t)
	if _, _, err := x.store.Append(event.Event{ID: "evt_0123456789abcdef", Kind: "x.end.failed", Session: x.alice.session, Time: x.at}); err != nil {
		t.Fatal(err)
	}
	req := x.req(t, "GET", "/api/v0/events?after=0&store="+x.store.ID(), nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("the stream: %v %v", resp, err)
	}
	defer resp.Body.Close()
	var got strings.Builder
	b := make([]byte, 1<<16)
	for err == nil && !strings.Contains(got.String(), "x.end.failed") {
		var n int
		n, err = resp.Body.Read(b)
		got.Write(b[:n])
	}
	if strings.Contains(got.String(), "x.end.failed") {
		t.Error("the stream goes on past an event of a key whose name could not be read")
	}
}

// What is said ahead of an answer (a 103) is not the answer: its status comes after, and a
// failed read is still told by it.
func TestAStatusAheadOfAnAnswerIsNotIt(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	for failed, want := range map[bool]int{false: http.StatusCreated, true: http.StatusInternalServerError} {
		c := x.callerWith(t, x.alice.key.Key)
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			w := x.api.tellingFor(rw, c)
			w.Header().Set("Link", "theirs")
			w.WriteHeader(http.StatusEarlyHints)
			if failed {
				c.fail(errors.New("unread"))
			}
			w.WriteHeader(http.StatusEarlyHints)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("theirs"))
			w.end()
		}))
		resp, err := http.Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		srv.Close()
		if err != nil || resp.StatusCode != want || strings.Contains(string(body), "theirs") == failed || (resp.Header.Get("Link") != "") == failed {
			t.Errorf("a read failed %v: %d %q %v, want %d", failed, resp.StatusCode, body, err, want)
		}
	}
}

// Nothing a route says of its answer after it was refused goes out either: no trailer, by the
// header it asks for then or by one it kept. A trailer of an answer that is sent does, by both.
// One whose sight fails after it began ends with none.
func TestNoTrailerFollowsARefusedAnswer(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	for _, when := range []string{"never", "before", "after"} {
		failed := when != "never"
		c := x.callerWith(t, x.alice.key.Key)
		if when == "before" {
			c.fail(errors.New("unread"))
		}
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			w := x.api.tellingFor(rw, c)
			kept := w.Header()
			kept.Set("Trailer", "X-Declared")
			if when != "never" { // set before the answer began, and one of them changed in place since
				kept.Set(http.TrailerPrefix+"X-Early", "theirs")
				kept.Set(http.TrailerPrefix+"X-Changed", "first theirs")
			}
			_, _ = w.Write([]byte("body"))
			if when == "after" {
				c.fail(errors.New("unread"))
			}
			w.Header().Set(http.TrailerPrefix+"X-Late", "theirs")
			kept.Set(http.TrailerPrefix+"X-Kept", "theirs")
			kept.Set("X-Declared", "theirs")
			if v := kept[http.TrailerPrefix+"X-Changed"]; v != nil {
				v[0] = "theirs"
			}
			_ = http.NewResponseController(w).Flush()
			w.end()
		}))
		resp, err := http.Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		got := fmt.Sprint(resp.Header, resp.Trailer)
		want := 3
		if failed {
			want = 0
		}
		if strings.Count(got, "theirs") != want || (string(body) == "body") != (when != "before") {
			t.Errorf("a read failed %s: %d %q %s", when, resp.StatusCode, body, got)
		}
	}
}

// A route that writes nothing but headers is answered with them.
func TestAnAnswerOfHeadersAloneKeepsThem(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	rec := httptest.NewRecorder()
	w := x.api.tellingFor(rec, x.callerWith(t, x.alice.key.Key))
	w.Header().Set("ETag", "its")
	w.end()
	if sent := rec.Result(); sent.StatusCode != http.StatusOK || sent.Header.Get("ETag") != "its" {
		t.Errorf("%d %v", sent.StatusCode, sent.Header)
	}
}

// However a route writes, what was decided by a read that failed is not sent: by a flush
// alone, by nothing written at all, and with what it had said of the answer.
func TestAnAnswerAFailedSightBegunIsNotSent(t *testing.T) {
	t.Parallel()
	x := newSightEnv(t)
	for how, c := range map[string]struct {
		failed bool
		write  func(w http.ResponseWriter)
		want   int
	}{
		"a write": {true, func(w http.ResponseWriter) { _, _ = w.Write([]byte("theirs")) }, 500},
		"a flush": {true, func(w http.ResponseWriter) {
			_ = http.NewResponseController(w).Flush()
			_, _ = w.Write([]byte("theirs"))
		}, 500},
		"nothing":              {true, func(http.ResponseWriter) {}, 500},
		"a 404":                {true, func(w http.ResponseWriter) { writeError(w, 404, "theirs") }, 500},
		"a 503":                {true, func(w http.ResponseWriter) { writeError(w, 503, "busy") }, 503},
		"a write, none failed": {false, func(w http.ResponseWriter) { _, _ = w.Write([]byte("theirs")) }, 200},
		"a flush, none failed": {false, func(w http.ResponseWriter) { _ = http.NewResponseController(w).Flush() }, 200},
		"nothing, none failed": {false, func(http.ResponseWriter) {}, 200},
	} {
		c0 := x.callerWith(t, x.alice.key.Key)
		if c.failed {
			c0.fail(errors.New("unread"))
		}
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			rw.Header().Set("Vary", "Origin") // set before the route ran: no answer of its own
			w := x.api.tellingFor(rw, c0)
			for _, h := range []string{"ETag", "Link", "X-Piece-Label"} {
				w.Header().Set(h, "theirs")
			}
			c.write(w)
			w.end()
		}))
		resp, err := http.Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		got := fmt.Sprint(resp.Header, string(body))
		if resp.StatusCode != c.want || strings.Contains(got, "theirs") == (c.want == 500) || resp.Header.Get("Vary") != "Origin" ||
			c.want >= 500 && resp.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s: %d %s", how, resp.StatusCode, got)
		}
	}
}
