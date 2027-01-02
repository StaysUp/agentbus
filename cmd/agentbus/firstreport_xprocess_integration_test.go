//go:build integration

package main

// A runner's first report across two processes: a real agentbus server and a
// real agentbus runner (#303). While the runner's first probe runs, control
// says it has not reported yet; when the report lands, control records
// runner.reported, which a client follows to read it at once rather than at
// its next poll; and the report carries the models a tool's own cache held in
// the runner's home before any turn of it.

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/testwait"
)

func TestXProcFirstReport(t *testing.T) {
	t.Parallel()
	x := startServer(t)
	scratch := t.TempDir()
	asked, release := filepath.Join(scratch, "asked"), filepath.Join(scratch, "release")
	// Codex's own models cache, as a person who used codex before has it.
	codexHome := t.TempDir()
	if err := os.WriteFile(filepath.Join(codexHome, "models_cache.json"),
		[]byte(`{"models":[{"slug":"gpt-6.1-sol","visibility":"list"},{"slug":"gpt-6-luna","visibility":"list"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	x.setAgentEnv("ABTEST_FAKE_AUTH_EXIT=0", "ABTEST_FAKE_STATUS_ASKED="+asked, "ABTEST_FAKE_STATUS_WAIT="+release,
		"CODEX_HOME="+codexHome)

	// Follow the record's new events, as a cockpit does.
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", x.base+"/api/v0/events", nil)
	req.Header.Set("Authorization", "Bearer "+x.tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /api/v0/events: %v %v", resp, err)
	}
	reported := make(chan string, 8)
	go func() {
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
		for sc.Scan() {
			data, ok := strings.CutPrefix(sc.Text(), "data: ")
			if !ok {
				continue
			}
			var e struct {
				Kind   string `json:"kind"`
				Runner string `json:"runner"`
			}
			if json.Unmarshal([]byte(data), &e) == nil && e.Kind == "runner.reported" {
				reported <- e.Runner
			}
		}
	}()

	x.startRunner(x.base, "first")
	// The probe is held in claude's status command: the runner is enrolled
	// and has reported nothing of its CLIs.
	testwait.ForFile(asked)
	r, ok := x.runnerNamed("first")
	if !ok || r.ReportedAt != nil || len(r.Harnesses) != 0 {
		t.Fatalf("while its first probe runs: %+v, want no reported_at and no rows", r)
	}
	select {
	case id := <-reported:
		t.Fatalf("runner.reported of %s before the probe ended", id)
	default:
	}

	// While its first probe runs, GET /api/v0/harnesses answers at once with
	// first in not_reported and every tool marked unchecked (never missing).
	readHarnesses := func() (struct {
		Harnesses []struct {
			Name    string `json:"name"`
			Found   bool   `json:"found"`
			Checked bool   `json:"checked"`
		} `json:"harnesses"`
		NotReported []struct {
			Runner string `json:"runner"`
			Name   string `json:"name"`
		} `json:"not_reported"`
	}, time.Duration) {
		t.Helper()
		start := time.Now()
		code, b := x.get("/api/v0/harnesses")
		d := time.Since(start)
		var out struct {
			Harnesses []struct {
				Name    string `json:"name"`
				Found   bool   `json:"found"`
				Checked bool   `json:"checked"`
			} `json:"harnesses"`
			NotReported []struct {
				Runner string `json:"runner"`
				Name   string `json:"name"`
			} `json:"not_reported"`
		}
		if code != 200 || json.Unmarshal(b, &out) != nil {
			t.Fatalf("GET /api/v0/harnesses: %d %s", code, b)
		}
		return out, d
	}
	hs, elapsed := readHarnesses()
	if elapsed >= 2*time.Second {
		t.Fatalf("GET /api/v0/harnesses waited %v while first probe held, want immediate answer", elapsed)
	}
	if len(hs.NotReported) != 1 || hs.NotReported[0].Runner != r.ID || hs.NotReported[0].Name != "first" {
		t.Fatalf("while probe held: not_reported = %+v, want %s", hs.NotReported, r.ID)
	}
	for _, h := range hs.Harnesses {
		if h.Found || h.Checked {
			t.Errorf("while probe held: %s found=%v checked=%v, want false/false", h.Name, h.Found, h.Checked)
		}
	}

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	id := testwait.Recv(t, "runner.reported on the events stream", reported)
	// On the event, the report is there to read.
	r, _ = x.runnerNamed("first")
	if id != r.ID || r.ReportedAt == nil {
		t.Fatalf("runner.reported of %s; the runner reads %+v", id, r)
	}
	hs, _ = readHarnesses()
	if len(hs.NotReported) != 0 {
		t.Fatalf("after runner.reported: not_reported = %+v, want empty", hs.NotReported)
	}
	for _, h := range hs.Harnesses {
		if h.Name == "claude" && (!h.Found || !h.Checked) {
			t.Errorf("after runner.reported: claude = %+v, want found+checked", h)
		}
	}
	for cli, want := range map[string][2]string{"claude": {"yes", ""}, "opencode": {"unknown", queue.ReasonNoLogin}} {
		if login, reason := r.login(cli); login != want[0] || reason != want[1] {
			t.Errorf("%s: login %q reason %q, want %v", cli, login, reason, want)
		}
	}

	// Codex's models, from its own cache, before any turn of codex.
	code, b := x.get("/api/v0/harnesses/codex/models?access=subscription")
	var list struct {
		Models []struct {
			ID string `json:"id"`
		} `json:"models"`
		Source string `json:"source"`
		Error  string `json:"error"`
	}
	if code != 200 || json.Unmarshal(b, &list) != nil {
		t.Fatalf("codex's models: %d %s", code, b)
	}
	var ids []string
	for _, m := range list.Models {
		ids = append(ids, m.ID)
	}
	if list.Source != "runner" || !slices.Equal(ids, []string{"gpt-6.1-sol", "gpt-6-luna"}) || list.Error != "" {
		t.Fatalf("codex's models before its first turn: %s", b)
	}
}
