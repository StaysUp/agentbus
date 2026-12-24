//go:build integration

package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/settings"
)

// A sandbox turn that ran commands and changed a file reads back both halves in
// one call: the files it changed (an isolated checkpoint), the commands it ran
// with their output (from its tool calls), and the network it was refused,
// beside the agent half's model calls. The file half is the turn's real
// changeset; the tool and network events are the record as the gateway writes
// them, joined to the turn by its id.
func TestTurnRecordBothHalves(t *testing.T) {
	t.Parallel()
	perm := filepath.Join(t.TempDir(), settings.PolicyFile)
	e, _ := diffEnv(t, perm)
	folder := t.TempDir()
	for p, c := range map[string]string{"a.txt": "one\ntwo\n", "gone.txt": "bye\n"} {
		if err := os.WriteFile(filepath.Join(folder, p), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sess := e.newSession(t, folder, true)
	turn := startTurn(t, e, `{"session":"`+sess+`","agent":"claude","prompt":"edit1"}`)
	waitEnded(t, e, turn.Turn)

	// The machine half's tool calls and a network refusal, as the gateway
	// records them, joined to the turn by its id.
	now := time.Now().UTC()
	ev := func(id string, at time.Duration, e event.Event) event.Event {
		e.ID, e.Time, e.Session, e.Turn = id, now.Add(at), turn.Session, turn.Turn
		return e
	}
	bash := func(id, cmd string) event.Event {
		return event.Event{Kind: event.ToolRequested, Vendor: "anthropic", ToolID: id, ToolName: "Bash",
			ToolInput: json.RawMessage(`{"command":` + jsonStr(cmd) + `}`)}
	}
	done := func(id, out string) event.Event {
		return event.Event{Kind: event.ToolCompleted, ToolID: id, ToolOutput: out, ToolError: boolp(false)}
	}
	appendAll(t, e.store,
		ev("evt_ta", 1*time.Second, bash("toolu_a", "echo hi")),
		ev("evt_ca", 2*time.Second, done("toolu_a", "hi\n")),
		ev("evt_tb", 3*time.Second, bash("toolu_b", "cat a.txt")),
		ev("evt_cb", 4*time.Second, done("toolu_b", "one\nTWO\n")),
		ev("evt_net", 5*time.Second, event.Event{Kind: event.NetworkRefused, Host: "example.com:443", Error: "not on the allow-list"}),
	)

	code, out := as(t, e, token, "GET", "/api/v0/turns/"+turn.Turn+"/record", "")
	if code != 200 {
		t.Fatalf("record: %d %s", code, out)
	}
	var rec TurnRecord
	if err := json.Unmarshal([]byte(out), &rec); err != nil {
		t.Fatal(err)
	}
	// Machine half, files first: the turn's real changeset (3 files, isolated).
	if len(rec.Files) != 3 {
		t.Fatalf("files %+v", rec.Files)
	}
	paths := map[string]bool{}
	for _, f := range rec.Files {
		paths[f.Path] = true
		if f.Diff != nil || f.Content != nil {
			t.Errorf("record should not embed per-file diffs: %s", f.Path)
		}
	}
	for _, p := range []string{"a.txt", "b.txt", "gone.txt"} {
		if !paths[p] {
			t.Errorf("changeset missing %s", p)
		}
	}
	// Then the commands it ran, with their output.
	if len(rec.Commands) != 2 || rec.Commands[0].Line != "echo hi" || rec.Commands[0].Output != "hi\n" ||
		rec.Commands[1].Line != "cat a.txt" || rec.Commands[1].Output != "one\nTWO\n" {
		t.Fatalf("commands %+v", rec.Commands)
	}
	// Then the network it was refused.
	if len(rec.Network) != 1 || rec.Network[0].Host != "example.com:443" {
		t.Fatalf("network %+v", rec.Network)
	}
	// And the agent half: its model calls and state.
	if rec.State != "completed" || rec.Agent != "claude" {
		t.Fatalf("header: state %q agent %q", rec.State, rec.Agent)
	}
}

// While the turn's job has not ended, the record reads state running with empty
// files — never finished with empty files, which would contradict /diff and
// /turns/{id} while the runner is still checkpointing.
func TestTurnRecordRunningState(t *testing.T) {
	t.Parallel()
	perm := filepath.Join(t.TempDir(), settings.PolicyFile)
	e, dir := diffEnv(t, perm)
	sess := e.newSession(t, t.TempDir(), true)
	turn := startTurn(t, e, `{"session":"`+sess+`","agent":"claude","prompt":"hold"}`)
	tokenOf(t, dir, "hold") // the turn is running, paused in its copy
	defer release(dir, "hold")

	code, out := as(t, e, token, "GET", "/api/v0/turns/"+turn.Turn+"/record", "")
	if code != 200 {
		t.Fatalf("record: %d %s", code, out)
	}
	var rec TurnRecord
	if err := json.Unmarshal([]byte(out), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.State != "working" {
		t.Fatalf("state %q, want running", rec.State)
	}
	if len(rec.Files) != 0 {
		t.Fatalf("a running turn has no checkpoint yet; files %+v", rec.Files)
	}
}

// After a Copy workspace's unapplied changes are discarded, GET
// /api/v0/turns/{id}/record reports discarded: true consistently with
// GET /api/v0/turns/{id} and GET /api/v0/turns/{id}/diff, while preserving the
// historical changed files list. Non-discarded turns (before discard, or a
// later turn in the same workspace after discard) omit discarded.
func TestTurnRecordDiscarded(t *testing.T) {
	t.Parallel()
	perm := filepath.Join(t.TempDir(), settings.PolicyFile)
	e, _ := diffEnv(t, perm)
	folder := t.TempDir()
	for p, c := range map[string]string{"a.txt": "one\ntwo\n", "gone.txt": "bye\n"} {
		if err := os.WriteFile(filepath.Join(folder, p), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	assertDiscarded := func(turnID string, want bool) TurnRecord {
		t.Helper()
		code, turnBody := as(t, e, token, "GET", "/api/v0/turns/"+turnID, "")
		if code != 200 {
			t.Fatalf("turn %s: %d %s", turnID, code, turnBody)
		}
		var one OneTurn
		if err := json.Unmarshal([]byte(turnBody), &one); err != nil {
			t.Fatal(err)
		}
		diff := diffOf(t, e, turnID)

		code, recBody := as(t, e, token, "GET", "/api/v0/turns/"+turnID+"/record", "")
		if code != 200 {
			t.Fatalf("record %s: %d %s", turnID, code, recBody)
		}
		var rec TurnRecord
		if err := json.Unmarshal([]byte(recBody), &rec); err != nil {
			t.Fatal(err)
		}
		var raw map[string]any
		if err := json.Unmarshal([]byte(recBody), &raw); err != nil {
			t.Fatal(err)
		}
		got, present := raw["discarded"]
		gotBool, isBool := got.(bool)

		if one.Turn.Discarded != want || diff.Discarded != want {
			t.Fatalf("turn %s: /turns discarded=%v, /diff discarded=%v, want %v", turnID, one.Turn.Discarded, diff.Discarded, want)
		}
		if rec.Discarded != want {
			t.Errorf("turn %s: TurnRecord.Discarded=%v, want %v", turnID, rec.Discarded, want)
		}
		if want {
			if !present || !isBool || !gotBool {
				t.Errorf("turn %s: /record discarded=%v (present=%v), want true (matching /turns and /diff)", turnID, got, present)
			}
		} else if present {
			t.Errorf("turn %s: /record unexpectedly included discarded=%v, want omitted", turnID, got)
		}
		return rec
	}

	checkFiles := func(rec TurnRecord, want map[string]string) {
		t.Helper()
		if len(rec.Files) != len(want) {
			t.Fatalf("files %+v, want %d entries (%v)", rec.Files, len(want), want)
		}
		got := map[string]string{}
		for _, f := range rec.Files {
			got[f.Path] = f.Change
			if f.Diff != nil || f.Content != nil {
				t.Errorf("record should not embed per-file diffs or content: %s", f.Path)
			}
		}
		for path, change := range want {
			if got[path] != change {
				t.Errorf("file %s: change %q, want %q", path, got[path], change)
			}
		}
	}

	sess := e.newSession(t, folder, true)
	first := startTurn(t, e, `{"session":"`+sess+`","agent":"claude","prompt":"edit1"}`)
	outcomeKept(t, e, first.Turn)

	wantFirstFiles := map[string]string{
		"a.txt":    "modified",
		"b.txt":    "added",
		"gone.txt": "deleted",
	}

	// Before discard: not marked discarded, historical files present.
	checkFiles(assertDiscarded(first.Turn, false), wantFirstFiles)

	// Discard the workspace's unapplied changes and wait for the recorded outcome.
	ws := wsOfTurn(t, e, first.Turn)
	if d := actWS(t, e, token, ws, "discard", ""); d.Kind != event.WorkspaceDiscarded {
		t.Fatalf("discard: %+v", d)
	}

	// After discard: /record agrees with /turns and /diff, and preserves files.
	checkFiles(assertDiscarded(first.Turn, true), wantFirstFiles)

	// A later non-discarded turn in the same workspace is not marked discarded.
	kept := startTurn(t, e, `{"session":"`+sess+`","agent":"claude","prompt":"edit2"}`)
	outcomeKept(t, e, kept.Turn)
	checkFiles(assertDiscarded(kept.Turn, false), map[string]string{"a.txt": "modified"})

	// The earlier discarded turn remains discarded with its historical files.
	checkFiles(assertDiscarded(first.Turn, true), wantFirstFiles)
}
