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

// #392 step 2: the issue's ten asks, made at once with $0.90 of a $1.00 cap
// spent, all passed the check, since none had spent anything yet. With
// hold_usd_per_turn = 0.04 each accepted ask holds $0.04 until it ends: two
// are accepted, and the other eight are refused with 403 and the cap's
// message, which names what was spent and what is held.
func TestAsksHoldAgainstTheCostCap(t *testing.T) {
	perm := filepath.Join(t.TempDir(), settings.PolicyFile)
	if err := os.WriteFile(perm, []byte("[limits]\nmax_cost_usd_per_tree = 1.00\nhold_usd_per_turn = 0.04\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, dir := askEnvWith(t, perm)
	root := e.firstTurn(t, t.TempDir(), "claude", "parent", true)
	ptok := tokenOf(t, dir, "parent")
	usd := 0.90
	if _, _, err := e.store.Append(event.Event{ID: "evt_parent", Kind: event.ModelResponded, Time: time.Now().UTC(),
		Session: root.Session, Turn: root.Turn, Exchange: "x-parent", Status: 200, CostUSD: &usd}); err != nil {
		t.Fatal(err)
	}
	accepted := 0
	for i := 0; i < 10; i++ {
		code, out := askRaw(t, e, ptok, `{"agent":"claude","prompt":"ask"}`)
		switch code {
		case 202:
			accepted++
		case 403:
			if !strings.Contains(out, "$1.00 in all") || !strings.Contains(out, "cost $0.90") || !strings.Contains(out, "hold $0.08 more") {
				t.Errorf("ask %d refused with %s, want the cap naming $0.90 spent and $0.08 held", i+1, out)
			}
		default:
			t.Fatalf("ask %d: %d %s", i+1, code, out)
		}
	}
	if accepted != 2 {
		t.Fatalf("%d of 10 asks accepted with $0.10 left and a $0.04 hold, want 2", accepted)
	}
	release(dir, "parent")
}
