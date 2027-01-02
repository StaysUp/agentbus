//go:build integration

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// xSideCheck is Claude Code 2.1.341's auto-mode check of a command, cut to its
// shape (seen 2026-12-15 against a local listener): another model, its own
// system prompt, the transcript as a user message, not streamed, no tools.
const xSideCheck = `{"model":"claude-sonnet-5","max_tokens":64,"thinking":{"type":"disabled"},` +
	`"system":[{"type":"text","text":"You are a security monitor for autonomous AI coding agents."}],` +
	`"messages":[{"role":"user","content":[{"type":"text","text":"<transcript>\n{\"user\":\"@PROMPT@\"}\n</transcript>\n"}]}]}`

// xNested is a `claude -p "Reply with the single word OK." --model haiku`
// the agent's shell ran, cut to its shape: Claude Code 2.1.341, through the
// turn's gateway, which its shell's variables name (2026-12-17, turns
// t_d2db0c737fbc4c92 and t_223250bbcc7546d1). It offers tools, under a system
// prompt of its own.
const xNested = `{"model":"claude-haiku-5-5","max_tokens":128000,"stream":true,` +
	`"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.341.5b6; cc_entrypoint=sdk-cli;"},` +
	`{"type":"text","text":"You are a Claude agent, built on Anthropic's Claude Agent SDK.","cache_control":{"type":"ephemeral","ttl":"1h"}}],` +
	`"messages":[{"role":"user","content":[{"type":"text","text":"Reply with the single word OK."}]}],` +
	`"tools":[{"name":"Agent","input_schema":{}},{"name":"Bash","input_schema":{}}]}`

// A side call across processes: control (agentbus server) and a runner
// (agentbus runner) are separate processes, and the agent's check of a
// command comes after its last answer, as Claude Code's can. Control's record
// carries side on the check's events, the check ends nothing (one
// turn.completed, the agent's), and the turn's reply and answers are the
// agent's own words, never the check's.
func TestXProcSideCallIsNotTheReply(t *testing.T) {
	t.Parallel()
	xSideCallIsNotTheReply(t, xSideCheck, "security monitor", "claude-sonnet-5",
		`{"id":"m","type":"message","role":"assistant","model":"claude-sonnet-5","content":[{"type":"text","text":"<severity>5</severity>"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
}

// Another program's call across processes: a claude -p the agent's shell ran
// offers tools under its own system prompt, and its "OK" ends with end_turn.
// It is marked side in control's record and is never the turn's reply or end.
func TestXProcOtherProgramIsNotTheReply(t *testing.T) {
	t.Parallel()
	xSideCallIsNotTheReply(t, xNested, "Reply with the single word OK.", "claude-haiku-5-5",
		`{"id":"m","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
}

// A hook's call across processes: the hook runs a program that calls the
// model through the turn's gateway before the agent's own first request. It
// does not carry the turn's prompt, so it never becomes the turn's line: it
// is marked side in control's record, and the agent's own calls are the
// turn's. Issue #544, 2026-12-18: on main the hook's call became the line,
// the agent's answer a side call, and the hook's "OK" the turn's reply.
func TestXProcHookFirstIsNotTheLine(t *testing.T) {
	t.Parallel()
	xSideCallIsNotTheReplyIn(t, "list the files", xFresh(), true, xNested, "Reply with the single word OK.", "claude-haiku-5-5",
		`{"id":"m","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
}

// A prompt that runs a Claude Code command, across processes: the agent's
// request carries the block that names the command, not the prompt, and its
// answer is the turn's reply, whether a hook calls the model before it or
// after it. Issue #574, 2026-12-19: the agent's calls were side calls, and
// the turn had no reply.
func TestXProcCommandHasItsReply(t *testing.T) {
	t.Parallel()
	own := strings.Replace(xFresh(), `"text":"@PROMPT@"`, `"text":"<command-message>hello</command-message>\n<command-name>/hello</command-name>\n`+
		`<command-args>world</command-args>\n"},{"type":"text","text":"Say hello to world.\n"`, 1)
	if !strings.Contains(own, "<command-name>/hello</command-name>") {
		t.Fatalf("the agent's request holds no command block: %s", own)
	}
	for name, first := range map[string]bool{"hook first": true, "hook last": false} {
		t.Run(name, func(t *testing.T) {
			xSideCallIsNotTheReplyIn(t, "/hello world", own, first, xNested, "Reply with the single word OK.", "claude-haiku-5-5",
				`{"id":"m","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
		})
	}
}

// xSideCallIsNotTheReply runs one turn whose agent sends its own request,
// then side (which the vendor tells by marker and answers with reply), and
// checks control's record: side's events marked, the agent's not, one
// turn.completed, and the agent's own words as the reply.
func xSideCallIsNotTheReply(t *testing.T, side, marker, sideModel, reply string) {
	xSideCallIsNotTheReplyIn(t, "list the files", xFresh(), false, side, marker, sideModel, reply)
}

// xSideCallIsNotTheReplyIn is xSideCallIsNotTheReply for a turn of prompt
// whose agent sends own, with side sent before it when first.
func xSideCallIsNotTheReplyIn(t *testing.T, prompt, own string, first bool, side, marker, sideModel, reply string) {
	folder := t.TempDir()
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), marker) {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, reply)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, streamedReply)
	}))
	t.Cleanup(vendor.Close)
	x := startServerUpstream(t, vendor.URL, "claude")
	order := []string{own, side}
	if first {
		order = []string{side, own}
	}
	bodies, _ := json.Marshal(map[string][]string{"*": order})
	x.setAgentEnv("ABTEST_FAKE_BODIES=" + string(bodies))
	x.addRunner("far", folder)
	fs := x.folders()
	session := x.runTurns(fs[0].Ref, fs[0].Machine, prompt)

	code, b := x.get("/api/v0/turns?session=" + session)
	var list struct {
		Turns []struct {
			ID         string `json:"id"`
			Model      string `json:"model"`
			ModelCalls int    `json:"model_calls"`
		} `json:"turns"`
	}
	if code != 200 || json.Unmarshal(b, &list) != nil || len(list.Turns) != 1 {
		t.Fatalf("GET turns: %d %s", code, b)
	}
	turn := list.Turns[0]
	if turn.Model != "claude-x" || turn.ModelCalls != 2 {
		t.Errorf("listed turn: model %q calls %d, want the agent's own claude-x and both calls", turn.Model, turn.ModelCalls)
	}
	code, b = x.get("/api/v0/turns/" + turn.ID)
	var one struct {
		Turn struct {
			Reply   string `json:"reply"`
			Replies []struct {
				Text string `json:"text"`
			} `json:"replies"`
		} `json:"turn"`
	}
	if code != 200 || json.Unmarshal(b, &one) != nil {
		t.Fatalf("GET turn: %d %s", code, b)
	}
	if one.Turn.Reply != "Noted: kiwi." || len(one.Turn.Replies) != 1 || one.Turn.Replies[0].Text != "Noted: kiwi." {
		t.Errorf("turn reply %q, replies %+v, want the agent's own answer once", one.Turn.Reply, one.Turn.Replies)
	}

	code, b = x.get("/api/v0/sessions/" + session + "/events")
	var page struct {
		Events []struct {
			Kind     string `json:"kind"`
			Exchange string `json:"exchange"`
			Model    string `json:"model"`
			Side     bool   `json:"side"`
		} `json:"events"`
	}
	if code != 200 || json.Unmarshal(b, &page) != nil {
		t.Fatalf("GET events: %d %s", code, b)
	}
	sideEx, ended, sideSeen := "", 0, 0
	for _, e := range page.Events {
		if e.Kind == "model.requested" && e.Model == sideModel {
			sideEx = e.Exchange
		}
	}
	if sideEx == "" {
		t.Fatalf("control's record holds no model.requested of the side call: %s", b)
	}
	for _, e := range page.Events {
		if e.Kind == "turn.completed" {
			ended++
		}
		if e.Exchange == sideEx {
			sideSeen++
			if !e.Side {
				t.Errorf("the side call's %s is not marked side", e.Kind)
			}
		} else if e.Side {
			t.Errorf("%s of exchange %q is marked side", e.Kind, e.Exchange)
		}
	}
	if sideSeen < 2 || ended != 1 {
		t.Errorf("the side call has %d events, the turn %d turn.completed; want its request and reply, and the agent's one end", sideSeen, ended)
	}
}
