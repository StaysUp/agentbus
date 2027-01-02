package store

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/redact"
)

// A session whose turns ran on different agents: each turn names its own
// agent, the session's row keeps the session's own agent, a transcript
// reads every turn's words and last reply without any earlier transcript,
// a turn that got one reads back the prompt its agent got, and a resume id
// from before a switch to another harness reads as stale.
func TestSessionAcrossAgents(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	exit0 := 0
	for _, e := range []event.Event{
		// The session's agent, as a record from before 0.6.14 never had one:
		// the row reads it, never a turn's.
		{ID: "sa_s", Kind: event.SessionAgent, Session: "s", AgentID: "a_haiku", Harness: "claude"},
		{ID: "1", Kind: event.RunStarted, Session: "s", Turn: "t1", Hold: "h1", Harness: "claude", AgentID: "a_haiku", Folder: "/w"},
		{ID: "2", Kind: event.TurnStarted, Session: "s", Turn: "t1", Text: "remember PELICAN", Harness: "claude", AgentID: "a_haiku", Folder: "/w"},
		{ID: "3", Kind: event.ModelRequested, Session: "s", Turn: "t1", Exchange: "x-1", Model: "claude-haiku"},
		{ID: "4", Kind: event.ModelResponded, Session: "s", Turn: "t1", Exchange: "x-1", Status: 200, Text: "OK"},
		{ID: "5", Kind: event.RunEnded, Session: "s", Turn: "t1", Hold: "h1", ExitCode: &exit0, ResumeID: "claude-sess"},
		{ID: "6", Kind: event.RunStarted, Session: "s", Turn: "t2", Hold: "h2", Harness: "codex", AgentID: "codex", Folder: "/w"},
		{ID: "7", Kind: event.TurnStarted, Session: "s", Turn: "t2", Text: "which word?", Context: "[earlier turns]\n\n",
			Harness: "codex", AgentID: "codex", Folder: "/w", Continuity: "transcript"},
		{ID: "8", Kind: event.ModelRequested, Session: "s", Turn: "t2", Exchange: "x-2", Model: "gpt"},
		{ID: "9", Kind: event.ModelResponded, Session: "s", Turn: "t2", Exchange: "x-2", Status: 200, Text: "PELICAN"},
		{ID: "10", Kind: event.RunEnded, Session: "s", Turn: "t2", Hold: "h2", ExitCode: &exit0},
	} {
		mustAppend(t, s, e)
	}

	list, err := s.Turns(TurnQuery{Session: "s", Limit: 10})
	if err != nil || len(list.Turns) != 2 || list.Turns[0].AgentID != "codex" || list.Turns[1].AgentID != "a_haiku" {
		t.Fatalf("turns %+v %v", list.Turns, err)
	}
	if p, _, found, err := s.TurnText("s", list.Turns[0].ID); err != nil || !found || p != "which word?" {
		t.Errorf("turn text prompt %q (found %v), want the person's words only", p, found)
	}
	snap, err := s.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if x := session(t, snap, "s"); x.Harness != "claude" || x.AgentID != "a_haiku" || x.FirstAgent != "claude" || x.FirstAgentID != "a_haiku" {
		t.Errorf("session agent %q (%q) first %q (%q), want claude (a_haiku) for both: the session's own, not its latest turn's codex", x.Harness, x.AgentID, x.FirstAgent, x.FirstAgentID)
	}

	tr, err := s.Transcript("s")
	if err != nil || len(tr) != 2 {
		t.Fatalf("transcript %+v %v", tr, err)
	}
	if tr[0] != (TranscriptTurn{Turn: "t1", Agent: "claude", AgentID: "a_haiku", Model: "claude-haiku", Prompt: "remember PELICAN", Reply: "OK"}) ||
		tr[1] != (TranscriptTurn{Turn: "t2", Agent: "codex", AgentID: "codex", Model: "gpt", Prompt: "which word?", Reply: "PELICAN"}) {
		t.Errorf("transcript %+v", tr)
	}

	if p, before, _, tr, found, err := s.TurnStart("s", "t2"); err != nil || !found || !tr || p != "[earlier turns]\n\nwhich word?" || p[before:] != "which word?" {
		t.Errorf("turn start %q %v %v %v, want a transcript turn: the context then the words", p, tr, found, err)
	}

	c, err := s.Continuation("s")
	if err != nil || c.Harness != "codex" || c.AgentID != "codex" || c.ResumeID != "claude-sess" || !c.ResumeStale {
		t.Errorf("continuation %+v %v, want codex now and claude's resume id from before the switch", c, err)
	}
	// Replay before the switch does not count: the transcript turn started
	// fresh, so its resume id, or a later one, holds everything.
	mustAppend(t, s, event.Event{ID: "1b", Kind: event.TurnStarted, Session: "r", Turn: "u1", Text: "a", ReplayFrom: "u0"})
	mustAppend(t, s, event.Event{ID: "1c", Kind: event.TurnStarted, Session: "r", Turn: "u2", Text: "b", Continuity: "transcript"})
	if used, err := s.UsedReplay("r"); err != nil || used {
		t.Errorf("used replay %v %v, want false after a transcript turn", used, err)
	}
	mustAppend(t, s, event.Event{ID: "1d", Kind: event.TurnStarted, Session: "r", Turn: "u3", Text: "c", ReplayFrom: "u2"})
	if used, err := s.UsedReplay("r"); err != nil || !used {
		t.Errorf("used replay %v %v, want true for a replay after it", used, err)
	}
	// A turn after the switch that gives a resume id makes it current.
	mustAppend(t, s, event.Event{ID: "11", Kind: event.TurnStarted, Session: "s", Turn: "t3", Text: "more", Harness: "codex", Continuity: "replay"})
	mustAppend(t, s, event.Event{ID: "12", Kind: event.RunEnded, Session: "s", Turn: "t3", Hold: "h3", ExitCode: &exit0, ResumeID: "codex-thread"})
	if c, err := s.Continuation("s"); err != nil || c.ResumeID != "codex-thread" || c.ResumeStale {
		t.Errorf("continuation %+v %v, want codex's id, current", c, err)
	}
}

// A transcript cuts a long text at TranscriptTextMax on a rune boundary and
// says so.
func TestTranscriptCutsLongText(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	long := strings.Repeat("é", TranscriptTextMax) // 2 bytes a rune
	mustAppend(t, s, event.Event{ID: "1", Kind: event.TurnStarted, Session: "s", Turn: "t1", Text: "x" + long})
	tr, err := s.Transcript("s")
	if err != nil || len(tr) != 1 {
		t.Fatalf("transcript %+v %v", tr, err)
	}
	if !tr[0].PromptCut || len(tr[0].Prompt) > TranscriptTextMax || !strings.HasPrefix(tr[0].Prompt, "x") ||
		strings.ContainsRune(tr[0].Prompt, '�') || tr[0].Reply != "" || tr[0].ReplyCut {
		t.Errorf("cut %d bytes, cut %v, reply %q", len(tr[0].Prompt), tr[0].PromptCut, tr[0].Reply)
	}
}

// A switch to another harness whose turn had nothing to show as text says no
// continuity, so no transcript turn marks the resume id from before it. The id
// still reads as stale: the run that gave it ran the other harness, so a later
// turn never hands one vendor's id to another (CodeRabbit, 2026-12-01). A
// session that stays on one harness, as a terminal's does, keeps its id
// current whatever its turns' continuity.
func TestResumeIDFromAnotherHarnessIsStale(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	exit0 := 0
	for _, e := range []event.Event{
		{ID: "1", Kind: event.RunStarted, Session: "s", Turn: "t1", Hold: "h1", Harness: "claude", Folder: "/w"},
		{ID: "2", Kind: event.TurnStarted, Session: "s", Turn: "t1", Harness: "claude", Folder: "/w"},
		{ID: "3", Kind: event.RunEnded, Session: "s", Turn: "t1", Hold: "h1", ExitCode: &exit0, ResumeID: "claude-sess"},
		{ID: "4", Kind: event.RunStarted, Session: "s", Turn: "t2", Hold: "h2", Harness: "codex", Folder: "/w"},
		{ID: "5", Kind: event.TurnStarted, Session: "s", Turn: "t2", Harness: "codex", Folder: "/w"},
		{ID: "6", Kind: event.RunEnded, Session: "s", Turn: "t2", Hold: "h2", ExitCode: &exit0},
		{ID: "7", Kind: event.RunStarted, Session: "term", Turn: "u1", Hold: "k1", Harness: "claude", Folder: "/w"},
		{ID: "8", Kind: event.TurnStarted, Session: "term", Turn: "u1", Harness: "claude", Folder: "/w"},
		{ID: "9", Kind: event.RunEnded, Session: "term", Turn: "u1", Hold: "k1", ExitCode: &exit0, ResumeID: "term-sess"},
		{ID: "10", Kind: event.TurnStarted, Session: "term", Turn: "u2", Harness: "claude", Folder: "/w"},
	} {
		mustAppend(t, s, e)
	}
	if c, err := s.Continuation("s"); err != nil || c.Harness != "codex" || c.ResumeID != "claude-sess" || !c.ResumeStale {
		t.Errorf("after a switch with no text: %+v %v, want claude's id read as stale", c, err)
	}
	if c, err := s.Continuation("term"); err != nil || c.ResumeID != "term-sess" || c.ResumeStale {
		t.Errorf("a terminal session on one harness: %+v %v, want its id current", c, err)
	}
}

// ResumeOwnLogin is the own_login of the run that gave the resume id, not of
// the newest run: a key run after an own-login run that gave no id leaves the
// id the own-login run's, in the real home (review of 0.6.11 slice 5).
func TestResumeOwnLogin(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	exit0 := 0
	for _, e := range []event.Event{
		{ID: "1", Kind: event.RunStarted, Session: "s", Turn: "t1", Hold: "h1", Harness: "claude", Folder: "/w", OwnLogin: true},
		{ID: "2", Kind: event.RunEnded, Session: "s", Turn: "t1", Hold: "h1", ExitCode: &exit0, ResumeID: "real-home"},
		{ID: "3", Kind: event.RunStarted, Session: "s", Turn: "t2", Hold: "h2", Harness: "claude", Folder: "/w", Access: "api"},
		{ID: "4", Kind: event.RunEnded, Session: "s", Turn: "t2", Hold: "h2", ExitCode: &exit0},
		{ID: "5", Kind: event.RunStarted, Session: "k", Turn: "u1", Hold: "k1", Harness: "claude", Folder: "/w", Access: "api"},
		{ID: "6", Kind: event.RunEnded, Session: "k", Turn: "u1", Hold: "k1", ExitCode: &exit0, ResumeID: "clean-home"},
	} {
		mustAppend(t, s, e)
	}
	if c, err := s.Continuation("s"); err != nil || c.ResumeID != "real-home" || !c.ResumeOwnLogin {
		t.Errorf("an id from an own-login run: %+v %v, want ResumeOwnLogin", c, err)
	}
	if c, err := s.Continuation("k"); err != nil || c.ResumeID != "clean-home" || c.ResumeOwnLogin {
		t.Errorf("an id from a key run: %+v %v, want no ResumeOwnLogin", c, err)
	}
}

// A piece sent ahead of its call is kept only under the hash of its bytes,
// so a call that names the hash reads what the runner sent.
func TestKeepPieceByItsHash(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	b := []byte(`{"role":"user","content":"a <b> & c"}`)
	h := body.Piece{JSON: b}.Hash()
	if kept, err := s.KeepPiece(strings.Repeat("0", 64), b); err != nil || kept {
		t.Fatalf("a piece under another hash: kept %v %v", kept, err)
	}
	if kept, err := s.KeepPiece(h, b); err != nil || !kept {
		t.Fatalf("a piece under its hash: kept %v %v", kept, err)
	}
	if got, found, err := s.PieceBytes(h); err != nil || !found || string(got) != string(b) {
		t.Fatalf("read back %q %v %v", got, found, err)
	}
}

// A piece a runner sent waits apart from pieces until the call that uses it
// is kept, and is let go then: pieces holds only what a call or reply
// names, so a manifest, a transport copy, is never in it (2026-12-14). A
// piece pieces holds already is not kept twice, and ForgetSent never
// touches a row of pieces.
func TestSentPiecesWaitApart(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	count := func(table string) int {
		t.Helper()
		var n int
		if err := s.r.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	msg := []byte(`{"role":"user","content":"hello"}`)
	manifest := []byte(`{"vendor":"anthropic","pieces":[]}`)
	hm, hc := body.Piece{JSON: msg}.Hash(), body.Piece{JSON: manifest}.Hash()
	for _, b := range [][]byte{msg, manifest} {
		if kept, err := s.KeepPiece(body.Piece{JSON: b}.Hash(), b); err != nil || !kept {
			t.Fatalf("kept %v %v", kept, err)
		}
	}
	if n := count("pieces"); n != 0 {
		t.Fatalf("pieces holds %d sent pieces before their call", n)
	}
	if _, found, _ := s.PieceBytes(hc); !found {
		t.Fatal("a sent piece is not read back while it waits")
	}
	if err := s.KeepCall(body.Call{Exchange: "x-1", Session: "s1", Vendor: "anthropic", Time: time.Unix(1793858039, 0).UTC(),
		Request: body.Request{Top: json.RawMessage(`{}`), Pieces: []body.Piece{{Kind: body.Message, Label: "user", JSON: msg}}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetSent([]string{hc, hm}); err != nil {
		t.Fatal(err)
	}
	if n := count("sent_pieces"); n != 0 {
		t.Errorf("%d sent pieces wait after their call was kept", n)
	}
	if _, found, _ := s.PieceBytes(hc); found {
		t.Error("the manifest is kept after its call")
	}
	if got, found, _ := s.PieceBytes(hm); !found || string(got) != string(msg) {
		t.Errorf("the call's message: %q %v", got, found)
	}
	// Sent again, a piece pieces holds is not kept twice, and forgetting
	// it leaves pieces as it was.
	if kept, err := s.KeepPiece(hm, msg); err != nil || !kept {
		t.Fatalf("kept %v %v", kept, err)
	}
	if err := s.ForgetSent([]string{hm}); err != nil {
		t.Fatal(err)
	}
	if count("sent_pieces") != 0 || count("pieces") != 1 {
		t.Errorf("sent %d, pieces %d; want 0 and 1", count("sent_pieces"), count("pieces"))
	}
	// A piece whose bytes control changed, to hide a credential of its own,
	// stays: its alias names it, so a piece sent again under that hash is
	// still read (CodeRabbit, 2026-12-14).
	const tok = "abc_control-only-sent-0123456789abcdef"
	redact.Known.Pin(tok)
	quoted := []byte(`{"vendor":"anthropic","note":"` + tok + `"}`)
	hq := body.Piece{JSON: quoted}.Hash()
	if kept, err := s.KeepPiece(hq, quoted); err != nil || !kept {
		t.Fatalf("kept %v %v", kept, err)
	}
	if err := s.ForgetSent([]string{hq}); err != nil {
		t.Fatal(err)
	}
	if got, found, _ := s.PieceBytes(hq); !found || strings.Contains(string(got), tok) {
		t.Errorf("a piece control changed, after ForgetSent: %q %v", got, found)
	}
}

// A model call is one turn's: its first event claims it, and an event of
// another turn naming it is never stored, alone or in a batch, where it
// stores none of the batch. A record from before the claims has each call
// claimed by its first event's turn when it opens.
func TestACallIsOneTurns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.db")
	s := open(t, path)
	call := func(id, session, turn string, kind event.Kind) event.Event {
		return event.Event{ID: id, Kind: kind, Session: session, Turn: turn, Exchange: "x-1"}
	}
	if _, _, err := s.Append(call("e1", "s1", "t1", event.ModelRequested)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Append(call("e2", "s1", "t1", event.ModelResponded)); err != nil {
		t.Fatalf("the turn's own reply: %v", err)
	}
	if _, stored, err := s.Append(call("e3", "s2", "t2", event.ModelRequested)); stored || !errors.Is(err, ErrCallOfAnotherTurn) {
		t.Fatalf("another turn's event of the call: stored %v, %v", stored, err)
	}
	last := s.Last()
	if _, err := s.AppendOnceAll([]event.Event{{ID: "e4", Kind: event.RunStarted, Session: "s2", Turn: "t2"}, call("e5", "s2", "t2", event.ModelResponded)}); !errors.Is(err, ErrCallOfAnotherTurn) {
		t.Fatalf("a batch naming another turn's call: %v", err)
	}
	if s.Last() != last {
		t.Fatal("a refused batch stored some of its events")
	}
	if got, err := s.AppendOnceAll([]event.Event{{ID: "e4", Kind: event.RunStarted, Session: "s2", Turn: "t2"}}); err != nil || !got[0] || s.Last() != last+1 {
		t.Fatalf("a batch after a refused one: %v %v", got, err)
	}
	// A record from before: its claims are made once, on open.
	if _, err := s.w.Exec(`DELETE FROM call_turns; DELETE FROM meta WHERE key = 'call_turns'`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = open(t, path)
	if other, err := s.ExchangeElsewhere("x-1", "s2", "t2"); err != nil || !other {
		t.Fatalf("the call's claim after an open: %v %v", other, err)
	}
}
