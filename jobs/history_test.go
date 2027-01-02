package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// A runner reads only the history of its own current attempt's session: a
// read naming another session, or a call of another session, is refused with
// 403, and so is a question of what control lacks of a turn it did not run.
func TestRunnerReadsOnlyItsOwnSession(t *testing.T) {
	s, rn, a := runningAttempt(t)
	j, _, err := s.cfg.Queue.CurrentAttempt(rn.ID, a.ID, a.Number)
	if err != nil {
		t.Fatal(err)
	}
	own := j.Session
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	now := time.Now().UTC()
	for _, e := range []event.Event{
		{ID: "e1", Kind: event.TurnStarted, Session: own, Turn: "t_own", Time: now, Context: "told, ", Text: "the words"},
		{ID: "e2", Kind: event.TurnStarted, Session: "other", Turn: "t_other", Time: now},
		{ID: "e3", Kind: event.ModelRequested, Session: "other", Turn: "t_other", Exchange: "x-other", Time: now},
	} {
		if _, _, err := st.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.KeepCall(body.Call{Exchange: "x-other", Session: "other", Vendor: "anthropic", Time: now, Size: 2,
		Request: body.Request{Top: json.RawMessage(`{}`), Pieces: []body.Piece{{Kind: body.Message, Label: "user", JSON: json.RawMessage(`{"secret":1}`)}}}}); err != nil {
		t.Fatal(err)
	}
	s.cfg.History = st
	read := func(q HistoryRead) (int, HistoryAnswer) {
		t.Helper()
		q.Number = a.Number
		b, _ := json.Marshal(q)
		r := httptest.NewRequest("POST", "/api/v0/runner/attempts/"+a.ID+"/read", bytes.NewReader(b))
		r.SetPathValue("id", a.ID)
		w := httptest.NewRecorder()
		s.read(w, r, rn)
		var out HistoryAnswer
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if code, out := read(HistoryRead{Op: ReadSessionTurns, Session: own}); code != 200 || string(out.Value) != `["t_own"]` {
		t.Fatalf("its own session's turns: %d %s", code, out.Value)
	}
	// A turn's message comes with where the person's own words begin in it.
	var start TurnStartValue
	if code, out := read(HistoryRead{Op: ReadTurnStart, Session: own, Turn: "t_own"}); code != 200 || json.Unmarshal(out.Value, &start) != nil ||
		start.Prompt != "told, the words" || start.Context != len("told, ") {
		t.Errorf("turn_start: %d %s", code, out.Value)
	}
	if code, _ := read(HistoryRead{Op: ReadSessionTurns, Session: "other"}); code != 403 {
		t.Fatalf("another session's turns: %d, want 403", code)
	}
	if code, _ := read(HistoryRead{Op: ReadCallContext, Session: own, Exchange: "x-other", Full: true}); code != 403 {
		t.Fatalf("another session's call, named under its own: %d, want 403", code)
	}
	if code, _ := read(HistoryRead{Op: ReadReply, Session: own, Exchange: "x-other"}); code != 403 {
		t.Fatalf("another session's reply, named under its own: %d, want 403", code)
	}

	held := func(session, turn string) int {
		t.Helper()
		b, _ := json.Marshal(HeldAsk{Protocol: ProtocolVersion, Session: session, Turn: turn, Events: []store.HeldEvent{{ID: "e2", Kind: "turn.started"}}})
		r := httptest.NewRequest("POST", "/api/v0/runner/record/held", bytes.NewReader(b))
		w := httptest.NewRecorder()
		s.held(w, r, rn)
		return w.Code
	}
	if code := held("other", "t_other"); code != 403 {
		t.Fatalf("what control lacks of a turn the runner did not run: %d, want 403", code)
	}
	if code := held(own, j.Turn); code != 403 {
		t.Fatalf("what control lacks of a turn the runner still runs: %d, want 403", code)
	}
}

// A held question whose runner stopped waiting stops, and says so with a
// 503: never a 200, which a runner would read as nothing lacking (Fable
// t_7de2f8c9c8e28cc5 P1).
func TestHeldStoppedAnswersNoOK(t *testing.T) {
	s, rn, a := runningAttempt(t)
	j, _, err := s.cfg.Queue.CurrentAttempt(rn.ID, a.ID, a.Number)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.cfg.Queue.End(rn.ID, a.ID, a.Number, queue.Finish{Status: queue.Finished}); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s.cfg.History = st
	b, _ := json.Marshal(HeldAsk{Protocol: ProtocolVersion, Session: j.Session, Turn: j.Turn, Events: []store.HeldEvent{{ID: "e", Kind: "turn.started"}}})
	ask := func(ctx context.Context) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/v0/runner/record/held", bytes.NewReader(b)).WithContext(ctx)
		w := httptest.NewRecorder()
		s.held(w, r, rn)
		return w
	}
	var l store.Lacking
	if w := ask(context.Background()); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &l) != nil || len(l.Events) != 1 {
		t.Fatalf("an ended turn's question: %d %s, want 200 naming the one event", w.Code, w.Body.Bytes())
	}
	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	if w := ask(stopped); w.Code != 503 {
		t.Fatalf("a question whose runner stopped waiting: %d %s, want 503", w.Code, w.Body.Bytes())
	}
}
