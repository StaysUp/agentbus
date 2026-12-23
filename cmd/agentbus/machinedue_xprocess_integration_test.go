//go:build integration

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/jobs"
)

// A client that only follows the stream learns of the machines as the
// Machines page shows them, across control and a separate runner process:
// each request to join as it is made, and how each one that did not join
// ended (refused, withdrawn, expired); a runner gone, and back once when it
// asks again, however often it asks after. None carries a code or a token.
// Before, the record said nothing of a request to join, and nothing of a
// runner back.
func TestXProcStreamTellsOfMachines(t *testing.T) {
	t.Parallel()
	clock := filepath.Join(t.TempDir(), "clock")
	x := startServerEnv(t, []string{"AGENTBUS_TEST_CLOCK_SKEW_FILE=" + clock})
	heard := x.follow()

	// ask asks to join as agentbus join does, and answers the request's id
	// and its token.
	var secrets []string
	ask := func(name string) (string, string) {
		t.Helper()
		b, _ := json.Marshal(jobs.EnrollRequest{Name: name, Protocol: jobs.ProtocolVersion})
		req, _ := http.NewRequest("POST", x.base+"/api/v0/runner/login", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var st jobs.LoginStarted
		if resp.StatusCode != 201 || json.NewDecoder(resp.Body).Decode(&st) != nil {
			t.Fatalf("ask to join: %d", resp.StatusCode)
		}
		secrets = append(secrets, st.Token, st.Code, strings.ReplaceAll(st.Code, "-", ""))
		return st.Login, st.Token
	}
	withdraw := func(tok string) int {
		t.Helper()
		req, _ := http.NewRequest("DELETE", x.base+"/api/v0/runner/login", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	refused, _ := ask("refused")
	if code, b := x.post("/api/v0/runners/pending/"+refused+"/refuse", nil); code/100 != 2 {
		t.Fatalf("refuse: %d %s", code, b)
	}
	withdrawn, tok := ask("withdrawn")
	if code := withdraw(tok); code != 204 {
		t.Fatalf("withdraw: %d", code)
	}
	if code := withdraw(tok); code != 409 {
		t.Fatalf("withdraw again: %d, want 409", code)
	}
	expires, _ := ask("expires")

	// A runner of its own process joins, the person approving it.
	home, folder := t.TempDir(), t.TempDir()
	box := x.startRunnerAt(x.base, "box", home, folder)
	f := x.folders()[0]

	// told is what the stream said of the machines, each as one line.
	told := func() []string {
		var out []string
		for _, e := range heard() {
			switch e.Kind {
			case event.RunnerAsked, event.RunnerDeclined:
				if e.Join == nil || e.Session != "" {
					t.Errorf("%s: join %+v, session %q", e.Kind, e.Join, e.Session)
					continue
				}
				if e.Join.Name == "box" {
					out = append(out, string(e.Kind)+" box")
					continue
				}
				out = append(out, strings.TrimSpace(string(e.Kind)+" "+e.Join.ID+" "+e.Join.Reason))
			case event.RunnerEnrolled, event.RunnerGone, event.RunnerBack:
				if e.Runner != f.Machine {
					t.Errorf("%s names %q, want %s", e.Kind, e.Runner, f.Machine)
				}
				out = append(out, string(e.Kind))
			}
		}
		return out
	}
	want := []string{"runner.asked " + refused, "runner.declined " + refused + " refused",
		"runner.asked " + withdrawn, "runner.declined " + withdrawn + " withdrawn",
		"runner.asked " + expires, "runner.asked box", "runner.enrolled"}
	waitFor(t, "the stream to tell of the requests to join", func() bool { return len(told()) >= len(want) })
	if got := told(); !slices.Equal(got, want) {
		t.Fatalf("the stream said\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// The runner stops, and control's clock passes the request's expiry:
	// the runner is gone, once, and the request expired.
	_ = box.Process.Signal(syscall.SIGTERM)
	_, _ = box.Process.Wait()
	moveClockOn(t, clock, 17*time.Minute)
	waitFor(t, "the runner gone and the request expired", func() bool { return len(told()) >= len(want)+2 })
	got := told()[len(want):]
	slices.Sort(got)
	if exp := []string{"runner.declined " + expires + " expired", "runner.gone"}; !slices.Equal(got, exp) {
		t.Fatalf("after the stop the stream said %q, want %q", got, exp)
	}
	want = told()

	// It runs again: back once. A request to join made after it is told
	// after it, with nothing between, while the runner goes on asking.
	x.runRunnerAt(x.base, "box", home, folder)
	waitFor(t, "the runner back", func() bool { return slices.Contains(told()[len(want):], "runner.back") })
	after, _ := ask("after")
	want = append(want, "runner.back", "runner.asked "+after)
	waitFor(t, "the request after", func() bool { return len(told()) >= len(want) })
	if got := told(); !slices.Equal(got, want) {
		t.Fatalf("the stream said\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, e := range heard() {
		b, _ := json.Marshal(e)
		for _, s := range secrets {
			if strings.Contains(string(b), s) {
				t.Errorf("%s carries a code or a token: %s", e.Kind, b)
			}
		}
	}
}
