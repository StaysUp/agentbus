//go:build integration

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/store"
)

// A runner reads a session's history from control (runner protocol 15),
// across processes: control (agentbus server) and a runner (agentbus runner)
// are separate processes. Once control confirms a finished turn, the runner
// removes it from its own store, and the session's next turn still continues
// with the whole history, read from control's record.

// readCounter is a proxy in front of control that counts the runner's reads
// of its sessions' history (POST .../attempts/{id}/read), and their bytes.
type readCounter struct {
	mu           sync.Mutex
	reads, bytes int
	srv          *httptest.Server
}

func newReadCounter(t *testing.T, control string) *readCounter {
	c := &readCounter{}
	u := mustURL(control)
	p := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(u) }, FlushInterval: -1}
	p.ModifyResponse = func(resp *http.Response) error {
		if !strings.HasSuffix(resp.Request.URL.Path, "/read") {
			return nil
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return err
		}
		c.mu.Lock()
		c.reads++
		c.bytes += len(b)
		c.mu.Unlock()
		resp.Body = io.NopCloser(strings.NewReader(string(b)))
		return nil
	}
	c.srv = httptest.NewServer(p)
	t.Cleanup(c.srv.Close)
	return c
}

// take answers the reads and bytes counted since the last take.
func (c *readCounter) take() (reads, bytes int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	reads, bytes = c.reads, c.bytes
	c.reads, c.bytes = 0, 0
	return reads, bytes
}

// runTurnIn runs prompt as the next turn of session, to its end.
func (x *xproc) runTurnIn(session, prompt string) string {
	t := x.t
	t.Helper()
	code, st := x.startTurnX(map[string]any{"agent": "claude", "prompt": prompt, "session": session})
	if code/100 != 2 || st.Turn == "" {
		t.Fatalf("turn %q: %d %+v", prompt, code, st)
	}
	waitFor(t, "turn "+prompt+" ended", func() bool {
		code, b := x.get("/api/v0/turns/" + st.Turn)
		var tr struct {
			Turn struct {
				State string `json:"state"`
			} `json:"turn"`
		}
		return code == 200 && json.Unmarshal(b, &tr) == nil && tr.Turn.State != "" && tr.Turn.State != "submitted" && tr.Turn.State != "working"
	})
	if _, b := x.get("/api/v0/turns/" + st.Turn); !strings.Contains(string(b), `"state":"completed"`) {
		t.Fatalf("turn %q did not finish: %s", prompt, b)
	}
	return st.Turn
}

// runnerTurns are the turns the runner's own store holds events of, read
// beside the runner, which holds the store open.
func (x *xproc) runnerTurns(name string) []store.TurnRef {
	x.t.Helper()
	st, err := store.OpenReadOnly(filepath.Join(x.runnerHomes[name], "events.db"))
	if err != nil {
		x.t.Fatal(err)
	}
	defer st.Close()
	turns, err := st.RecordedTurns()
	if err != nil {
		x.t.Fatal(err)
	}
	return turns
}

func TestXProcNextTurnReadsHistoryFromControl(t *testing.T) {
	folder := t.TempDir()
	v := newXVendor(t)
	x := startServerUpstream(t, v.srv.URL, "claude")
	bodies, _ := json.Marshal(map[string][]string{"*": {xFresh()}})
	x.setAgentEnv("ABTEST_FAKE_BODIES=" + string(bodies))
	x.addRunner("far", folder)
	fs := x.folders()
	session := x.runTurns(fs[0].Ref, fs[0].Machine, "remember the word kiwi")

	// Control confirmed the turn, so the runner's own store holds nothing
	// of it: control's record is the turn's one copy.
	waitFor(t, "the runner's store holds no turn", func() bool { return len(x.runnerTurns("far")) == 0 })

	x.runTurnIn(session, "which word?")
	// The next turn's request carries the first turn's history: own replay
	// read it from control, since the runner holds none of it.
	got := v.with("which word?")
	if len(got) == 0 {
		t.Fatal("the next turn reached no vendor")
	}
	if !strings.Contains(got[0], "remember the word kiwi") {
		t.Fatalf("the next turn's request does not carry the first turn's history:\n%s", got[0])
	}
	if !hasKind(x.recordKinds(session), "run.ended") {
		t.Fatal("control's record lacks the turns' ends")
	}
}

// The cost of reading a session's history from control, measured at the
// session's 21st turn: the runner's reads, and the bytes of their answers.
func TestXProcHistoryReadCostAtTurn21(t *testing.T) {
	folder := t.TempDir()
	v := newXVendor(t)
	x := startServerUpstream(t, v.srv.URL, "claude")
	bodies, _ := json.Marshal(map[string][]string{"*": {xFresh()}})
	x.setAgentEnv("ABTEST_FAKE_BODIES=" + string(bodies))
	c := newReadCounter(t, x.base)
	x.addRunnerVia(c.srv.URL, "far", folder)
	fs := x.folders()
	session := x.runTurns(fs[0].Ref, fs[0].Machine, "turn 1")
	for i := 2; i <= 21; i++ {
		c.take()
		x.runTurnIn(session, fmt.Sprintf("turn %d", i))
		reads, n := c.take()
		if i == 2 || i == 21 {
			t.Logf("turn %d: %d reads of control's record, %d bytes", i, reads, n)
		}
		if reads == 0 {
			t.Fatalf("turn %d read none of its history from control", i)
		}
	}
	if got := v.with("turn 21"); len(got) == 0 || !strings.Contains(got[0], "turn 20") || !strings.Contains(got[0], "turn 1\"") {
		t.Fatal("turn 21's request does not carry the session's whole history")
	}
}
