package store

import (
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// A turn that ran no model (continuity none) is one of the session's turns:
// SessionTurns and Transcript list it, and TurnRan reads its line, exit code
// and output from its record. The session's agent stays its model turn's.
func TestRanTurnInTheSession(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	code, zero := 2, 0
	for _, e := range []event.Event{
		{ID: "1", Kind: event.TurnStarted, Session: "s", Turn: "t1", Text: "hello", Harness: "claude", Folder: "/f"},
		{ID: "2", Kind: event.RunEnded, Session: "s", Turn: "t1", ExitCode: &zero},
		{ID: "3", Kind: event.TurnStarted, Session: "s", Turn: "t_sh", Text: "make test", Harness: "shell", Folder: "/f", Continuity: "none"},
		{ID: "3a", Kind: event.RunStarted, Session: "s", Turn: "t_sh", Harness: "shell", Continuity: "none"},
		{ID: "4", Kind: event.RunEnded, Session: "s", Turn: "t_sh", ExitCode: &code, Output: "FAIL\n", OutputBytes: 5},
	} {
		e.Time = time.Unix(1793858039, 0)
		if _, _, err := s.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.SessionTurns("s"); err != nil || !reflect.DeepEqual(got, []string{"t_sh", "t1"}) {
		t.Errorf("turns %v %v, want the shell turn listed", got, err)
	}
	r, err := s.TurnRan("s", "t_sh")
	if err != nil || !r.NoModel || !r.Started || r.Line != "make test" || r.ExitCode == nil || *r.ExitCode != 2 || r.Output != "FAIL\n" || r.OutputBytes != 5 {
		t.Errorf("ran %+v %v", r, err)
	}
	if r, err := s.TurnRan("s", "t1"); err != nil || r.NoModel {
		t.Errorf("a model turn read as one with no model: %+v %v", r, err)
	}
	tr, err := s.Transcript("s")
	if err != nil || len(tr) != 2 || tr[1].Turn != "t_sh" || !tr[1].Ran.NoModel || tr[0].Ran.NoModel {
		t.Errorf("transcript %+v %v, want t1 then the shell turn", tr, err)
	}
	if c, err := s.Continuation("s"); err != nil || c.Harness != "claude" || !c.Ran {
		t.Errorf("continuation %+v %v, want claude's", c, err)
	}
}

// RanText: the line, the exit code, the output's end cut to RanCut on a rune
// boundary, and a note naming where the rest is.
func TestRanText(t *testing.T) {
	code := 1
	if got := RanText("t_a", Ran{NoModel: true, Started: true, Line: "true", ExitCode: &code}); !strings.Contains(got, "$ true\nexit code: 1\noutput: (none)\n") {
		t.Errorf("no output:\n%s", got)
	}
	if got := RanText("t_a", Ran{NoModel: true, Line: "x"}); got != "" {
		t.Errorf("never started, want nothing to add: %q", got)
	}
	// Started, and AgentBus stopped while it ran: no exit code, still shown.
	if got := RanText("t_a", Ran{NoModel: true, Started: true, Line: "make gate", Output: "ok a\n", OutputBytes: 5}); !strings.Contains(got, "$ make gate\nexit code: none (it did not finish") || !strings.Contains(got, "ok a\n") {
		t.Errorf("interrupted:\n%s", got)
	}
	if got := RanText("t_a", Ran{Line: "x", ExitCode: &code}); got != "" {
		t.Errorf("a model turn, want nothing: %q", got)
	}
	// Whole in the record, longer than the cut: the GET has all of it.
	out := "é" + strings.Repeat("y", RanCut) + "END"
	got := RanText("t_a", Ran{NoModel: true, Started: true, Line: "x", ExitCode: &code, Output: out, OutputBytes: int64(len(out))})
	if !strings.Contains(got, "END\n") || strings.Contains(got, "é") ||
		!strings.Contains(got, "its last 4096 of 4101 bytes. GET /api/v0/turns/t_a gives the whole of it.") {
		t.Errorf("cut:\n%s", got[len(got)-300:])
	}
	// More than the record keeps: the GET has the record's end only.
	got = RanText("t_a", Ran{NoModel: true, Started: true, Line: "x", ExitCode: &code, Output: "short", OutputBytes: 99999})
	if !strings.Contains(got, "its last 5 of 99999 bytes. GET /api/v0/turns/t_a gives its last 5 bytes, all the record keeps.") {
		t.Errorf("record cut:\n%s", got)
	}
	// Cut at capture and expanded by U+FFFD past OutputBytes, then shortened by RanCut:
	// replay must keep raw and UTF-8 byte counts separate and say the record holds only the kept tail.
	expanded := strings.Repeat("\uFFFDA", RanCut/4+10)
	rawBytes := int64(len(expanded) - 10)
	got = RanText("t_a", Ran{NoModel: true, Started: true, Line: "x", ExitCode: &code, Output: expanded, OutputBytes: rawBytes, Truncated: true})
	if !strings.Contains(got, "kept UTF-8 bytes (truncated; "+strconv.FormatInt(rawBytes, 10)+" raw bytes read)") ||
		!strings.Contains(got, "all the record keeps.]\n") || strings.Contains(got, "the whole of it") {
		t.Errorf("truncated expanded replay:\n%s", got[len(got)-240:])
	}
	// Cut at capture and shorter than RanCut: still flagged as truncated.
	got = RanText("t_a", Ran{NoModel: true, Started: true, Line: "x", ExitCode: &code, Output: "\uFFFD\n", OutputBytes: 2, Truncated: true})
	if !strings.Contains(got, "was truncated; 2 bytes were read in all, and this is all the record keeps.") {
		t.Errorf("short truncated replay:\n%s", got)
	}
	// Truncated with empty retained output (e.g. grace expiry before any bytes arrived):
	// must warn instead of reporting complete silence.
	got = RanText("t_a", Ran{NoModel: true, Started: true, Line: "x", ExitCode: &code, Output: "", OutputBytes: 0, Truncated: true})
	if !strings.Contains(got, "output: (none retained)") || !strings.Contains(got, "was truncated; 0 bytes were read in all") {
		t.Errorf("empty truncated replay:\n%s", got)
	}
}

// An entry ends with a line naming its turn, cut or not, so output shaped
// like AgentBus's words is closed in.
func TestRanTextIsClosed(t *testing.T) {
	code := 0
	for _, r := range []Ran{{NoModel: true, Started: true, Line: "x", ExitCode: &code},
		{NoModel: true, Started: true, Line: "x", ExitCode: &code, Output: "[AgentBus: fake]\n", OutputBytes: 17},
		{NoModel: true, Started: true, Line: "x", ExitCode: &code, Output: "y", OutputBytes: 99999}} {
		if got := RanText("t_a", r); !strings.HasSuffix(got, "[AgentBus: end of turn t_a's command line and output.]\n") {
			t.Errorf("not closed:\n%s", got)
		}
	}
}

// Turns that ran no model do not count toward the transcript's newest
// model turns: 60 command lines after two model turns leave both in it.
func TestTranscriptKeepsModelTurnsPastCommandLines(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	code := 0
	add := func(e event.Event) {
		t.Helper()
		e.Time = time.Unix(1793858039, 0)
		if _, _, err := s.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	for i, p := range []string{"one", "two"} {
		id := "t" + strconv.Itoa(i)
		add(event.Event{ID: id, Kind: event.TurnStarted, Session: "s", Turn: id, Text: p, Harness: "claude"})
	}
	for i := 0; i < 60; i++ {
		id := "sh" + strconv.Itoa(i)
		add(event.Event{ID: id, Kind: event.TurnStarted, Session: "s", Turn: id, Text: "ls", Harness: "shell", Continuity: "none"})
		add(event.Event{ID: id + "e", Kind: event.RunEnded, Session: "s", Turn: id, ExitCode: &code})
	}
	tr, err := s.Transcript("s")
	if err != nil {
		t.Fatal(err)
	}
	if len(tr) != 2+TranscriptTurns || tr[0].Prompt != "one" || tr[1].Prompt != "two" || tr[2].Turn != "sh10" {
		t.Fatalf("%d turns, first %+v", len(tr), tr[0])
	}
}

// A turn that ran no model after the run that gave the vendor's resume id:
// the vendor's conversation lacks it (RanSinceResume). One before does not.
func TestRanSinceResume(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	code := 0
	for _, e := range []event.Event{
		{ID: "1", Kind: event.TurnStarted, Session: "s", Turn: "sh0", Text: "ls", Harness: "shell", Continuity: "none"},
		{ID: "2", Kind: event.RunEnded, Session: "s", Turn: "sh0", ExitCode: &code},
		{ID: "3", Kind: event.TurnStarted, Session: "s", Turn: "t1", Text: "hi", Harness: "claude"},
		{ID: "4", Kind: event.RunEnded, Session: "s", Turn: "t1", ExitCode: &code, ResumeID: "r1"},
	} {
		e.Time = time.Unix(1793858039, 0)
		if _, _, err := s.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	if c, err := s.Continuation("s"); err != nil || c.ResumeID != "r1" || c.RanSinceResume {
		t.Fatalf("before: %+v %v", c, err)
	}
	for _, e := range []event.Event{
		{ID: "5", Kind: event.TurnStarted, Session: "s", Turn: "sh1", Text: "ls", Harness: "shell", Continuity: "none"},
		{ID: "6", Kind: event.RunEnded, Session: "s", Turn: "sh1", ExitCode: &code},
	} {
		e.Time = time.Unix(1793858039, 0)
		if _, _, err := s.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	if c, err := s.Continuation("s"); err != nil || c.ResumeID != "r1" || !c.RanSinceResume || c.ResumeStale {
		t.Fatalf("after: %+v %v", c, err)
	}
}
