//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// Start real control from a queue with an unpublished terminal refusal. No
// runner or model is needed: the delivery decision was already saved.
func TestXProcSavedRefusalPublisherStartsAndStops(t *testing.T) {
	home := t.TempDir()
	q, err := queue.Open(filepath.Join(home, "jobs.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	r, err := q.RegisterRunner(queue.DefaultTeam, "fixture", []string{"agent:claude"}, "fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	create := func() queue.Job {
		t.Helper()
		j, _, err := q.Create(queue.DefaultTeam, queue.KindTurn, "",
			queue.Spec{Harness: "claude", Folder: "/fixture", Prompt: "work"}, queue.Links{})
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	target, work := create(), create()
	on, err := q.RegisterOn(queue.DefaultTeam, queue.OnTurnCompleted, work.Turn, target.Session, "", queue.Maker{})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, a, ok, _, err := q.Take(r.ID, time.Minute, queue.LaneInteractive)
		if err != nil || !ok {
			t.Fatalf("take: %t %v", ok, err)
		}
		if _, cancel, err := q.Start(r.ID, a.ID, a.Number, time.Minute); err != nil || cancel {
			t.Fatalf("start: %t %v", cancel, err)
		}
		if _, err := q.End(r.ID, a.ID, a.Number, queue.Finish{Status: queue.Finished}); err != nil {
			t.Fatal(err)
		}
	}
	const reason = "the saved agent was removed"
	if n, err := q.FireOns(queue.DefaultTeam, func(turn string) (bool, error) { return turn == work.Turn, nil },
		nil, nil, func(queue.Spec) (queue.Spec, string) { return queue.Spec{}, reason }); n != 0 || err != nil {
		t.Fatalf("save refusal: %d %v", n, err)
	}
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
	x := &xproc{t: t, bin: agentbusBinary(t), serverHome: home}
	for round := range 2 {
		addr, cmd := x.spawnCmd(t, "control", []string{"server", "-listen", "127.0.0.1:0", "-replay=false"},
			append(os.Environ(), "AGENTBUS_HOME="+home), reListening)
		x.base, x.tok = "http://"+addr, readToken(t, home)
		var notices []event.Event
		waitFor(t, "the saved refusal to reach the record", func() bool {
			status, raw := x.get("/api/v0/sessions/" + target.Session + "/events")
			if status != 200 {
				return false
			}
			var page struct{ Events []event.Event }
			if err := json.Unmarshal(raw, &page); err != nil {
				t.Fatal(err)
			}
			notices = nil
			for _, e := range page.Events {
				if e.Kind == event.DeliveryRefused {
					notices = append(notices, e)
				}
			}
			return len(notices) != 0
		})
		if len(notices) != 1 || notices[0].ID != "dr_"+on.ID+"_"+work.Turn ||
			notices[0].Session != target.Session || notices[0].Error != reason {
			t.Fatalf("round %d: wrong saved notice %+v", round, notices)
		}
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		exited := make(chan error, 1)
		go func() { exited <- cmd.Wait() }()
		select {
		case err := <-exited:
			if err != nil {
				t.Fatal("control did not stop cleanly")
			}
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-exited
			t.Fatal("control did not join its workers on stop")
		}
	}
	// Shutdown must have acknowledged the append before closing its queue.
	q, err = queue.Open(filepath.Join(home, "jobs.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	q.ReportRefusedWith(func(queue.Refusal) error {
		t.Error("a published notice remained pending after control stopped")
		return nil
	})
	if err := queue.NewRefusalPublisher(q, queue.DefaultTeam).Publish(nil); err != nil {
		t.Fatal(err)
	}
	jobs, err := q.List(queue.DefaultTeam, queue.Filter{Kind: queue.KindTurn}, 10)
	if err != nil || len(jobs) != 2 {
		t.Fatalf("publication created a delivery turn: jobs=%d err=%v", len(jobs), err)
	}
}
