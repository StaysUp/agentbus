//go:build integration

package main

// A message sent after a discard of the workspace was asked for (issue
// #403) across real processes: control, a runner of its own, the fake agent
// and a fake vendor. The turn that works is given the message sent before
// the discard, and never the one sent after it, which runs after the
// discard as a turn of its own.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

const (
	beforeBarrierX = "also fix the README while you are at it"
	afterBarrierX  = "start over, another way, from scratch"
)

// barrierVendor is a fake vendor that keeps every call's body and answers
// each with reply. Once a call carries mark it writes stop0, and once more
// calls came after that one it writes stop1.
func barrierVendor(t *testing.T, reply, mark, stop0, stop1 string, more int) (url string, seen func() []string) {
	var mu sync.Mutex
	var calls []string
	first := -1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || len(b) == 0 {
			return
		}
		mu.Lock()
		calls = append(calls, string(b))
		if first < 0 && strings.Contains(string(b), mark) {
			first = len(calls) - 1
			os.WriteFile(stop0, []byte("seen"), 0o600)
		}
		if first >= 0 && len(calls)-1-first >= more {
			os.WriteFile(stop1, []byte("seen"), 0o600)
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string{}, calls...)
	}
}

// barrierMessage is POST /api/v0/turns' answer to a message to a busy
// session.
type barrierMessage struct {
	Turn    string `json:"turn"`
	State   string `json:"state"`
	Message string `json:"message"`
	Steer   string `json:"steer"`
}

func sendBarrierMessage(t *testing.T, x *xproc, session, prompt string) barrierMessage {
	t.Helper()
	code, raw := x.post("/api/v0/turns", map[string]any{"session": session, "prompt": prompt})
	var m barrierMessage
	if code != http.StatusAccepted || json.Unmarshal(raw, &m) != nil || m.State != queue.MessagePending || m.Steer != queue.SteerOffered {
		t.Fatalf("the message %q: %d %s", prompt, code, raw)
	}
	return m
}

// barrierMessageState is GET /api/v0/sessions/{id}/messages/{message}.
func barrierMessageState(x *xproc, session, id string) (state, turn, deliveredTo string) {
	code, raw := x.get("/api/v0/sessions/" + session + "/messages/" + id)
	var m struct {
		State       string `json:"state"`
		Turn        string `json:"turn"`
		DeliveredTo string `json:"delivered_to"`
	}
	if code != 200 || json.Unmarshal(raw, &m) != nil {
		return "", "", ""
	}
	return m.State, m.Turn, m.DeliveredTo
}

// Turn 1 works in a Copy workspace. The person sends a message, asks for a
// discard of the workspace, and sends another message. Turn 1 is given the
// first and never the second: no model call of it carries the second, even
// 40 calls after one carried the first, over several of the runner's
// heartbeats. Turn 1 ends, the discard runs, then the second message runs as
// a turn of its own. The first is never a turn, so the stream never says it was
// asked; the second is asked once, when it shows: after turn 1's end and
// before its own start.
func TestXProcMessageAfterADiscard(t *testing.T) {
	t.Parallel()
	var c steerXRun
	for _, r := range steerXRuns() {
		if r.name == "anthropic/copy" {
			c = r
		}
	}
	if c.name == "" {
		t.Fatal("no anthropic/copy case")
	}
	dir := t.TempDir()
	gate, stop0, stop1 := filepath.Join(dir, "go"), filepath.Join(dir, "stop0"), filepath.Join(dir, "stop1")
	vendor, seen := barrierVendor(t, c.reply, beforeBarrierX, stop0, stop1, 40)

	x := startServerEnv(t, []string{c.upstreamVar + "=" + vendor}, c.harness)
	x.setModelKey("openrouter", testORKey)
	// Discard requires a full copy. Linux overlays cannot restore a checkpoint.
	x.setAgentEnv("AGENTBUS_USERNS=off")
	// Turn 1 (prompt "one"): its first call, the wait at the gate, then
	// step1 until a call carried the first message, then step2 until 40 more
	// calls came.
	x.setAgentEnv(c.firstVar+"="+c.first, "ABTEST_FAKE_WAIT="+gate, "ABTEST_FAKE_WAIT_PROMPT=one",
		c.afterVar+"=["+c.step1+","+c.step2+"]", "ABTEST_FAKE_AFTER_PROMPT=one",
		"ABTEST_FAKE_AFTER_UNTIL="+stop0, "ABTEST_FAKE_AFTER_HOLD=1="+stop1)
	x.addRunner("far", t.TempDir())
	heard := x.follow()
	session, ws := sessionIn(t, x, x.folders()[0], "copy")
	one := startAs(t, x, x.tok, session, c.harness, "one")
	waitFor(t, "turn 1's first call", func() bool { return len(seen()) >= 1 })

	before := sendBarrierMessage(t, x, session, beforeBarrierX)
	code, raw := x.post("/api/v0/workspaces/"+ws+"/discard", nil)
	if code != http.StatusAccepted {
		t.Fatalf("the discard: %d %s", code, raw)
	}
	after := sendBarrierMessage(t, x, session, afterBarrierX)
	if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "turn 1 ended", func() bool { return x.turnState(one.Turn) == queue.TurnCompleted })
	// Every call of turn 1 is made by now: none carries the second message.
	afterNote := jsonQuoteX(event.NoteMark + " with a message from the person, sent to this session while you work (message " + after.Message + ")")
	for _, b := range seen() {
		if strings.Contains(b, afterNote[1:len(afterNote)-1]) {
			t.Fatalf("a call of turn 1 carries the message sent after the discard:\n%s", b)
		}
	}
	discarded := awaitAction(t, x.get, ws, code, raw)
	if discarded.Kind != event.WorkspaceDiscarded {
		t.Fatalf("the discard's outcome: %+v", discarded)
	}
	var state, afterTurn string
	waitFor(t, "the message sent after the discard is no longer pending", func() bool {
		state, afterTurn, _ = barrierMessageState(x, session, after.Message)
		return state != "" && state != queue.MessagePending
	})
	if state != queue.MessageTurn {
		t.Fatalf("the message sent after the discard is %s, want a turn of its own", state)
	}
	waitFor(t, "its turn completed", func() bool { return x.turnState(afterTurn) == queue.TurnCompleted })
	if state, _, to := barrierMessageState(x, session, before.Message); state != queue.MessageDelivered || to != one.Turn {
		t.Fatalf("the message sent before the discard: %s to %s, want delivered to turn 1", state, to)
	}
	for _, e := range x.noteEvents(session) {
		for _, a := range e.Added {
			if string(a.Message) == after.Message {
				t.Fatalf("the record holds the message sent after the discard as a note of turn %s", e.Turn)
			}
		}
	}
	// The next turn asked: by then the stream has told of all before it.
	last := startAs(t, x, x.tok, session, c.harness, "last")
	waitFor(t, "the last turn's turn.asked", func() bool {
		return slices.ContainsFunc(heard(), func(e event.Event) bool { return e.Kind == event.TurnAsked && e.Turn == last.Turn })
	})
	var asked []string
	var oneEnded, afterAsked, afterTaken, afterStarted int64
	for _, e := range heard() {
		switch {
		case e.Kind == event.TurnAsked:
			asked = append(asked, e.Turn)
			if e.Turn == afterTurn {
				afterAsked = e.Seq
			}
		case e.Kind == event.TurnTaken && e.Turn == before.Turn:
			t.Fatal("turn.taken for the message turn 1 took in")
		case e.Kind == event.TurnTaken && e.Turn == afterTurn:
			afterTaken = e.Seq
		case e.Kind == event.RunEnded && e.Turn == one.Turn:
			oneEnded = e.Seq
		case e.Kind == event.TurnStarted && e.Turn == afterTurn:
			afterStarted = e.Seq
		}
	}
	if want := []string{one.Turn, afterTurn, last.Turn}; !slices.Equal(asked, want) {
		t.Fatalf("turn.asked of %v, want %v: the message turn 1 took in is %s", asked, want, before.Turn)
	}
	if oneEnded == 0 || afterAsked < oneEnded || afterTaken < afterAsked || afterStarted < afterTaken {
		t.Fatalf("turn 1 ended at %d, the message was asked at %d, taken at %d and started at %d; want that order", oneEnded, afterAsked, afterTaken, afterStarted)
	}
	// The discard ran before the message's own turn started.
	code, evs := x.get("/api/v0/sessions/" + session + "/events")
	var page struct {
		Events []event.Event `json:"events"`
	}
	if code != 200 || json.Unmarshal(evs, &page) != nil {
		t.Fatalf("events: %d", code)
	}
	var started int64
	for _, e := range page.Events {
		if e.Kind == event.TurnStarted && e.Turn == afterTurn {
			started = e.Seq
		}
	}
	if started == 0 || discarded.Seq == 0 || discarded.Seq > started {
		t.Fatalf("the discard's outcome (seq %d) is not before the message's turn.started (seq %d)", discarded.Seq, started)
	}
}
