//go:build integration

package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/testwait"
)

// #392: asks a turn makes under the cost cap wait for a place. Once the tree
// has spent its cap, the ones still waiting end failed with the cap's message
// and never start. (The test from the issue, waiting for the asks to end
// instead of for a time.)
func TestQueuedAskDoesNotStartPastTheCostCap(t *testing.T) {
	perm := filepath.Join(t.TempDir(), settings.PolicyFile)
	if err := os.WriteFile(perm, []byte("[limits]\nmax_cost_usd_per_tree = 1.00\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, dir := askEnvWith(t, perm)
	root := e.firstTurn(t, t.TempDir(), "claude", "parent", true)
	ptok := tokenOf(t, dir, "parent")

	spend := func(id, session, turn string, usd float64) {
		if _, _, err := e.store.Append(event.Event{ID: "evt_" + id, Kind: event.ModelResponded, Time: time.Now().UTC(),
			Session: session, Turn: turn, Exchange: "x-" + id, Status: 200, CostUSD: &usd}); err != nil {
			t.Fatal(err)
		}
	}
	spend("parent", root.Session, root.Turn, 0.90)

	// $0.90 of $1.00: all three asks are accepted.
	a1 := ask(t, e, ptok, `{"agent":"claude","prompt":"a1"}`)
	a2 := ask(t, e, ptok, `{"agent":"claude","prompt":"a2"}`)
	a3 := ask(t, e, ptok, `{"agent":"claude","prompt":"a3"}`)
	release(dir, "parent")

	// a1 runs and takes the tree to $1.40.
	tokenOf(t, dir, "a1")
	spend("a1", a1.Session, a1.Turn, 0.50)
	release(dir, "a1")

	// Each waits until it ended, or until it started, which fails at once.
	for _, a := range []struct {
		Started
		prompt string
	}{{a2, "a2"}, {a3, "a3"}} {
		var j queue.Job
		started := false
		testwait.Until(t, "ask "+a.prompt+" to end", func() bool {
			if _, err := os.Stat(filepath.Join(dir, "env-"+a.prompt)); err == nil {
				started = true
				return true
			}
			var err error
			j, err = e.q.JobByTurn(queue.DefaultTeam, a.Turn)
			return err == nil && j.State != queue.Queued && j.State != queue.Taken && j.State != queue.Running
		})
		if started {
			t.Fatalf("%s started after its tree spent $1.40 of a $1.00 cap", a.prompt)
		}
		var res queue.Result
		_ = json.Unmarshal(j.Result, &res)
		if j.State != queue.Failed || !strings.Contains(res.Refused, "$1.00 in all") {
			t.Errorf("ask %s past the cap: state %s, result %s", a.prompt, j.State, j.Result)
		}
	}
}
