//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A turn's end always reaches the session that opened its session, across
// processes (control and a separate runner). Twice in two days (2026-11-29 and
// 2026-11-30) a builder finished and nobody heard: its session had been opened
// with POST /api/v0/sessions by a coordinator's turn, its turn started with
// POST /api/v0/turns, and no on was registered, so its end, and a review result
// later delivered into it, went nowhere. Opening a session with a turn token
// now registers that on (api/on.go, reportToOpener).

// hearTurn is a turn as GET /api/v0/turns lists it, with its origin.
type hearTurn struct {
	ID     string `json:"id"`
	State  string `json:"state"`
	Origin *struct {
		Kind    string `json:"kind"`
		Session string `json:"session"`
		Turn    string `json:"turn"`
	} `json:"origin"`
}

// turnsIn is session's turns, newest first.
func (x *xproc) turnsIn(session string) []hearTurn {
	x.t.Helper()
	code, b := x.get("/api/v0/turns?session=" + session)
	if code != 200 {
		x.t.Fatalf("GET /api/v0/turns?session=%s: %d %s", session, code, b)
	}
	var page struct {
		Turns []hearTurn `json:"turns"`
	}
	if err := json.Unmarshal(b, &page); err != nil {
		x.t.Fatalf("turns: %v: %s", err, b)
	}
	return page.Turns
}

// heard is the turns of session that carry the result of turn work.
func (x *xproc) heard(session, work string) []hearTurn {
	var out []hearTurn
	for _, t := range x.turnsIn(session) {
		if t.Origin != nil && t.Origin.Kind == "result" && t.Origin.Turn == work {
			out = append(out, t)
		}
	}
	return out
}

// onsOver is the ons that watch session.
func (x *xproc) onsOver(session string) []map[string]any {
	x.t.Helper()
	code, b := x.get("/api/v0/ons")
	if code != 200 {
		x.t.Fatalf("GET /api/v0/ons: %d %s", code, b)
	}
	var page struct {
		Ons []map[string]any `json:"ons"`
	}
	if err := json.Unmarshal(b, &page); err != nil {
		x.t.Fatalf("ons: %v: %s", err, b)
	}
	var out []map[string]any
	for _, o := range page.Ons {
		if f, ok := o["filter"].(map[string]any); ok && f["session"] == session {
			out = append(out, o)
		}
	}
	return out
}

// askedSession is the session an ask opened, read from AGENTBUS_FAKE_ASKED.
func askedSession(t *testing.T, asked string) (session, turn string) {
	t.Helper()
	b, err := os.ReadFile(asked)
	if err != nil || !strings.HasPrefix(string(b), "202 ") {
		t.Fatalf("the ask through control's API: %v %s", err, b)
	}
	var st struct {
		Session string `json:"session"`
		Turn    string `json:"turn"`
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(string(b), "202 ")), &st); err != nil || st.Session == "" {
		t.Fatalf("the ask's reply: %v %s", err, b)
	}
	return st.Session, st.Turn
}

// hearWait is how long a chain of a few fake turns and their deliveries may
// take.
var hearWait = waitDeadline(30 * time.Second)

// startAsker starts the person's turn "ask someone" in a direct workspace of
// folder, on a separate runner, and returns its session.
func startAsker(t *testing.T, x *xproc, folder string) string {
	t.Helper()
	x.addRunner("far", folder)
	fs := x.folders()
	code, st := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref,
		"machine": fs[0].Machine, "prompt": "ask someone", "isolate": false})
	if code/100 != 2 || st.Session == "" {
		t.Fatalf("POST /api/v0/turns: %d %+v", code, st)
	}
	return st.Session
}

// Case 1 (t_0acdebf5edec6093): a turn opens a session with POST
// /api/v0/sessions and starts a turn in it with POST /api/v0/turns, and
// registers no on. The asked turn's end reaches the asking session.
func TestXProcHandAskedTurnReachesTheAsker(t *testing.T) {
	folder := t.TempDir()
	asked := filepath.Join(t.TempDir(), "asked")
	x := startServer(t, "claude")
	x.setAgentEnv(
		`AGENTBUS_FAKE_ASK={"agent":"claude","prompt":"do the work"}`,
		"AGENTBUS_FAKE_ASK_BARE=1",
		"AGENTBUS_FAKE_ASKED="+asked,
		`AGENTBUS_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"fake-resume-1"}`,
	)
	asker := startAsker(t, x, folder)
	waitForN(t, "the ask", hearWait, func() bool { _, err := os.Stat(asked); return err == nil })
	_, work := askedSession(t, asked)

	waitForN(t, "the asked turn's result in the asking session", hearWait, func() bool {
		return len(x.heard(asker, work)) == 1
	})
}

// Case 2 (t_10c90a8d4a09c789): a builder's session was opened by hand, as in
// case 1, and the builder asks for a review through ask_agent. The review's
// result is delivered into the builder's session as a turn AgentBus starts
// (origin result), and that turn's end reaches the session that opened the
// builder's session too.
func TestXProcResultTurnReachesTheOpener(t *testing.T) {
	folder := t.TempDir()
	asked := filepath.Join(t.TempDir(), "asked")
	mcpOut := filepath.Join(t.TempDir(), "mcp-out")
	x := startServer(t, "claude")
	review, _ := json.Marshal(map[string]any{"name": "ask_agent", "arguments": map[string]any{"agent": "claude", "prompt": "reviewing"}})
	x.setAgentEnv(
		`AGENTBUS_FAKE_ASK={"agent":"claude","prompt":"build it"}`,
		"AGENTBUS_FAKE_ASK_BARE=1",
		"AGENTBUS_FAKE_ASKED="+asked,
		"AGENTBUS_FAKE_MCP_PROMPT=build it", "AGENTBUS_FAKE_MCP="+string(review), "AGENTBUS_FAKE_MCP_OUT="+mcpOut,
		`AGENTBUS_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"fake-resume-1"}`,
	)
	asker := startAsker(t, x, folder)
	waitForN(t, "the ask", hearWait, func() bool { _, err := os.Stat(asked); return err == nil })
	builder, _ := askedSession(t, asked)

	// The review's result, delivered into the builder's session.
	var result string
	waitForN(t, "the review's result in the builder's session", hearWait, func() bool {
		for _, tt := range x.turnsIn(builder) {
			if tt.Origin != nil && tt.Origin.Kind == "result" && tt.Origin.Session != asker {
				result = tt.ID
				return true
			}
		}
		return false
	})
	if b, _ := os.ReadFile(mcpOut); !strings.HasPrefix(string(b), "200 ") || strings.Contains(string(b), `"isError":true`) {
		t.Fatalf("the builder's ask_agent call: %s", b)
	}
	waitForN(t, "the result turn's end in the opener's session", hearWait, func() bool {
		return len(x.heard(asker, result)) == 1
	})
}

// No duplicates: a turn asks as the ask_agent app did until 0.6.10 (a session,
// an on over it of its own, then the turn), and later follows up in that
// session with POST /api/v0/turns. The session has one on, and each of its two
// turns reaches the asker once.
func TestXProcFollowUpReachesTheAskerOnce(t *testing.T) {
	folder := t.TempDir()
	asked := filepath.Join(t.TempDir(), "asked")
	x := startServer(t, "claude")
	x.setAgentEnv(
		`AGENTBUS_FAKE_ASK={"agent":"claude","prompt":"do the work"}`,
		"AGENTBUS_FAKE_ASKED="+asked,
		`AGENTBUS_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"fake-resume-1"}`,
	)
	asker := startAsker(t, x, folder)
	waitForN(t, "the ask", hearWait, func() bool { _, err := os.Stat(asked); return err == nil })
	session, first := askedSession(t, asked)
	waitForN(t, "the first result", hearWait, func() bool { return len(x.heard(asker, first)) == 1 })

	// The asker's next turn follows up in the asked session with its own token.
	if code, st := x.startTurnX(map[string]any{"session": asker, "agent": "claude", "prompt": "follow up"}); code/100 != 2 {
		t.Fatalf("POST /api/v0/turns follow up: %d %+v", code, st)
	}
	var second string
	waitForN(t, "the follow-up turn", hearWait, func() bool {
		b, err := os.ReadFile(asked + ".followup")
		if err != nil {
			return false
		}
		var st struct {
			Turn string `json:"turn"`
		}
		_, j, _ := strings.Cut(string(b), " ")
		json.Unmarshal([]byte(j), &st)
		second = st.Turn
		return strings.HasPrefix(string(b), "202 ") && second != ""
	})
	waitForN(t, "the follow-up's result", hearWait, func() bool { return len(x.heard(asker, second)) == 1 })

	// Every turn has ended; give the control loop a few more ticks to make a
	// second delivery, were there one to make.
	time.Sleep(2 * time.Second)
	if n := len(x.heard(asker, first)); n != 1 {
		t.Fatalf("the first turn reached the asker %d times, want 1", n)
	}
	if n := len(x.heard(asker, second)); n != 1 {
		t.Fatalf("the follow-up reached the asker %d times, want 1", n)
	}
	if ons := x.onsOver(session); len(ons) != 1 {
		t.Fatalf("ons over the asked session: %v, want 1", ons)
	}
}
