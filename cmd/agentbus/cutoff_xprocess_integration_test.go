//go:build integration

package main

// A turn outlives calls of its runner that are cut off on their way, across
// processes: control and a runner of their own, with a proxy between them. The
// proxy takes the start of each record batch and of the turn's end once, and
// answers 408 in control's name, as control does when a call does not arrive
// whole in time (jobs, whole). The runner took every answer
// under 500 for control's decision, so one such answer refused the turn's
// start, lost a part of its record, or dropped its end, and control ended a
// finished turn failed, runner_lost.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path"
	"sync"
	"testing"

	"github.com/staysup/agentbus/jobs"
)

func TestXProcTurnOutlivesCallsCutOff(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	x := startServer(t, "claude")
	control, err := url.Parse(x.base)
	if err != nil {
		t.Fatal(err)
	}
	rp := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(control) }, FlushInterval: -1}
	var mu sync.Mutex
	calls := map[string]int{}
	px := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		op := path.Base(r.URL.Path)
		if op == "record" || op == "finish" {
			mu.Lock()
			calls[op]++
			cut := calls[op]%2 == 1
			mu.Unlock()
			if cut {
				io.CopyN(io.Discard, r.Body, 1)
				// Control's own answer, with its mark: a proxy's 408 is
				// no answer already (runner, callLimit).
				w.Header().Set(jobs.ReplyHeader, jobs.ReplyControl)
				http.Error(w, "cut off", http.StatusRequestTimeout)
				return
			}
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(func() { px.CloseClientConnections(); px.Close() })
	x.setAgentEnv("ABTEST_FAKE_STDOUT=done")
	x.addRunnerVia(px.URL, "far", folder)
	fs := x.folders()
	code, st := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref, "machine": fs[0].Machine,
		"prompt": "hello"})
	if code/100 != 2 || st.Turn == "" {
		t.Fatalf("start: %d %+v", code, st)
	}
	if state, why := waitEndedState(t, x, st.Turn); state != "completed" {
		t.Fatalf("the turn ended %s (%s) after calls of its runner were cut off, want completed", state, why)
	}
	kinds := x.recordKinds(st.Session)
	for _, k := range []string{"turn.started", "run.started", "run.ended"} {
		if !hasKind(kinds, k) {
			t.Errorf("control's record lacks %s: %v", k, kinds)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if calls["record"] < 2 || calls["finish"] < 2 {
		t.Errorf("the runner sent %d record batches and %d ends, want each cut off sent again", calls["record"], calls["finish"])
	}
}
