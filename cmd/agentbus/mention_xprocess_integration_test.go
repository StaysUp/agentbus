//go:build integration

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// A prompt that names a file in the folder ("@path", as every CodeRabbit
// review comment does), across processes: control and a separate runner,
// whose own replay builds each turn's history. Claude Code 2.1.333 puts
// that file's read in front of the prompt, its Read call in a user message
// of its own (seen 2026-12-01 against a local listener):
//
//	[user: Read call] [user: Read result, context, prompt] [system] ...
//
// Before the fix the runner's replay refused every such request of a
// replayed turn as "a request came before the turn's main thread's first
// one", and Claude Code exited 1 (12 turns, 2026-11-30 to 2026-12-01).

const xReadCall = `{"role":"user","content":[{"type":"text","text":"<system-reminder>\nCalled the Read tool with the following input: {\"file_path\":\"/f/a.go\"}\n</system-reminder>","cache_control":{"type":"ephemeral"}}]}`

// xNamedFile is a request in that layout, then extra.
func xNamedFile(extra ...string) string {
	msgs := append([]string{xReadCall,
		`{"role":"user","content":[{"type":"text","text":"<system-reminder>\nResult of calling the Read tool:\n1\tpackage a\n</system-reminder>\n"},` +
			`{"type":"text","text":"<system-reminder>\nctx\n</system-reminder>"},{"type":"text","text":"@PROMPT@"}]}`, xEnv}, extra...)
	return `{"model":"claude-x","messages":[` + strings.Join(msgs, ",") + `],"tools":[{"name":"Bash","input_schema":{}}],"stream":true}`
}

func TestXProcPromptThatNamesAFile(t *testing.T) {
	t.Parallel()
	v := newXVendor(t)
	x := startServerUpstream(t, v.srv.URL, "claude")
	loop := xNamedFile(`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"cat a.go"}}]}`,
		`{"role":"user","content":[{"tool_use_id":"toolu_1","type":"tool_result","content":"package a","is_error":false}]}`)
	named := []string{xNamedFile(), loop}
	bodies, _ := json.Marshal(map[string][]string{
		"Review comment at @a.go at line 1": named,
		"first @a.go":                       named,
		// The turn after it sends the same context, as Claude Code does.
		"after it": {`{"model":"claude-x","messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>\nctx\n</system-reminder>"},` +
			`{"type":"text","text":"@PROMPT@"}]},` + xEnv + `],"tools":[{"name":"Bash","input_schema":{}}],"stream":true}`},
		"*": {xFresh()},
	})
	x.setAgentEnv("ABTEST_FAKE_BODIES=" + string(bodies))
	x.addRunner("far", t.TempDir())
	fs := x.folders()

	// A replayed turn whose prompt names a file: both of its calls reach the
	// vendor, each with the turn before it in front.
	s1 := x.runTurns(fs[0].Ref, fs[0].Machine, "turn one", "Review comment at @a.go at line 1", "turn three")
	got := v.with("Review comment at @a.go")
	if len(got) < 2 {
		t.Fatalf("the vendor got %d requests of the turn that names a file, want its 2 (and turn three's)", len(got))
	}
	for _, b := range got[:2] {
		if !strings.Contains(b, `"text":"turn one"`) {
			t.Errorf("a request of the turn that names a file lacks turn one's history:\n%s", b)
		}
	}
	// The turn after it is built from its record.
	three := v.with(`"turn three"`)
	if len(three) != 1 || !strings.Contains(three[0], "Review comment at @a.go") || !strings.Contains(three[0], "toolu_1") {
		t.Errorf("turn three's history lacks the turn that names a file:\n%s", three)
	}

	// A session whose first turn names a file: not a compaction, and the
	// next turn carries it.
	s2 := x.runTurns(fs[0].Ref, fs[0].Machine, "first @a.go", "after it")
	after := v.with(`"after it"`)
	if len(after) != 1 || !strings.Contains(after[0], "Called the Read tool") || strings.Contains(after[0], "compacted its context") {
		t.Errorf("the turn after a first turn that names a file:\n%s", after)
	}
	if len(after) == 1 && strings.Count(after[0], `<system-reminder>\nctx\n</system-reminder>`) != 1 {
		t.Errorf("the turn after a first turn that names a file carries the context %d times, want once",
			strings.Count(after[0], `<system-reminder>\nctx\n</system-reminder>`))
	}
	for _, s := range []string{s1, s2} {
		for _, k := range []string{"replay.failed", "history.compacted"} {
			if hasKind(x.recordKinds(s), k) {
				t.Errorf("session %s has %s", s, k)
			}
		}
	}
}
