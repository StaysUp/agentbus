//go:build integration

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// A prompt that runs a Claude Code command or skill ("/hello world"), across
// processes: control and a separate runner, whose own replay builds each
// turn's history. Claude Code 2.1.352 sends no block that is the prompt: the
// block that names the command, then the command's own text (seen 2026-12-18
// against a local listener):
//
//	[user: context, <command-name>/hello</command-name>..., the command's text] [system] ...
//
// Before the fix the runner's replay refused every request of a replayed turn
// in that layout, so the turn failed; and a session whose first turn ran a
// command went on by Claude Code's own resume, its history not rebuilt.

const xHelloCommand = `{"type":"text","text":"<command-message>hello</command-message>\n<command-name>/hello</command-name>\n<command-args>world</command-args>\n"},` +
	`{"type":"text","text":"Say hello to world.\n"}`

// xCommand is a request in that layout, then extra.
func xCommand(extra ...string) string {
	msgs := append([]string{`{"role":"user","content":[{"type":"text","text":"<system-reminder>\nctx\n</system-reminder>"},` + xHelloCommand + `]}`, xEnv}, extra...)
	return `{"model":"claude-x","messages":[` + strings.Join(msgs, ",") + `],"tools":[{"name":"Bash","input_schema":{}}],"stream":true}`
}

// startCommandX starts control and a runner whose fake claude sends the
// command's layout, a call and its tool loop, for "/hello world", and a
// fresh request for any other prompt.
func startCommandX(t *testing.T) (*xproc, *xVendor) {
	v := newXVendor(t)
	x := startServerUpstream(t, v.srv.URL, "claude")
	loop := xCommand(`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"ls"}}]}`,
		`{"role":"user","content":[{"tool_use_id":"toolu_1","type":"tool_result","content":"a.go","is_error":false}]}`)
	bodies, _ := json.Marshal(map[string][]string{
		"/hello world": {xCommand(), loop},
		"*":            {xFresh()},
	})
	x.setAgentEnv("ABTEST_FAKE_BODIES=" + string(bodies))
	x.addRunner("far", t.TempDir())
	return x, v
}

// A replayed turn that runs a command: both of its calls reach the vendor,
// each with the turn before it in front and the command's text, and the turn
// after it is built from its record.
func TestXProcPromptThatRunsACommand(t *testing.T) {
	t.Parallel()
	x, v := startCommandX(t)
	fs := x.folders()
	x.runTurns(fs[0].Ref, fs[0].Machine, "turn one", "/hello world", "turn three")
	var command []string
	for _, b := range v.with("Say hello to world.") {
		if !strings.Contains(b, `"turn three"`) {
			command = append(command, b)
		}
	}
	if len(command) != 2 {
		t.Fatalf("the vendor got %d requests of the turn that runs a command, want its 2", len(command))
	}
	for _, b := range command {
		if !strings.Contains(b, `"text":"turn one"`) || !strings.Contains(b, "command-args") {
			t.Errorf("a request of the turn that runs a command lacks turn one's history or the command's block:\n%s", b)
		}
	}
	three := v.with(`"turn three"`)
	if len(three) != 1 || !strings.Contains(three[0], "Say hello to world.") || !strings.Contains(three[0], "toolu_1") {
		t.Errorf("turn three's history lacks the turn that runs a command:\n%s", three)
	}
}

// A session whose first turn runs a command: the next turn goes on by own
// replay, with that turn's calls and its tool call in front.
func TestXProcTurnAfterACommandReplays(t *testing.T) {
	t.Parallel()
	x, v := startCommandX(t)
	fs := x.folders()
	session := x.runTurns(fs[0].Ref, fs[0].Machine, "/hello world", "after it")
	code, b := x.get("/api/v0/sessions/" + session + "/events")
	var page struct {
		Events []struct {
			Kind       string `json:"kind"`
			Text       string `json:"text"`
			Continuity string `json:"continuity"`
		} `json:"events"`
	}
	if code != 200 || json.Unmarshal(b, &page) != nil {
		t.Fatalf("GET events: %d %s", code, b)
	}
	continuity := ""
	for _, e := range page.Events {
		if e.Kind == "turn.started" && e.Text == "after it" {
			continuity = e.Continuity
		}
	}
	if continuity != "replay" {
		t.Errorf("the turn after a first turn that runs a command goes on by %q, want replay", continuity)
	}
	after := v.with(`"after it"`)
	if len(after) != 1 || !strings.Contains(after[0], "Say hello to world.") || !strings.Contains(after[0], "toolu_1") {
		t.Errorf("the turn after a first turn that runs a command lacks its history:\n%s", after)
	}
}
